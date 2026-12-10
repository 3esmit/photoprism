package similarity

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/photoprism/photoprism/pkg/fs"
)

const packedDHash = "dhash-u64-v1"

var ErrPairCursor = errors.New("pair results changed; start a new search")
var ErrPairSource = errors.New("file unavailable")

type PairQuery struct {
	Minimum         float64
	Maximum         *float64
	Stack           string
	target          string
	consume         func(*hashCatalog, int) error
	FileUID, Cursor string
	Count           int
}

func (q PairQuery) Validate() error {
	if !validStack(q.Stack) || q.Maximum != nil && (math.IsNaN(*q.Maximum) || *q.Maximum < q.Minimum || *q.Maximum > 100) || math.IsNaN(q.Minimum) || q.Minimum < 0 || q.Minimum > 100 || q.Count < 1 || q.Count > 250 || len(q.Cursor) > 160 || len(q.FileUID) > 42 {
		return errors.New("invalid pair search")
	}
	return nil
}

type PairPage struct {
	Pairs                                        []HashPair
	Eligible, Indexed, Missing, Stale, Verifying int
	SourceReady                                  bool
	Next                                         string
}

func fingerprintVersion() string {
	runtime, _ := os.ReadFile("/opt/photoprism/similarity/runtime.sha256")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(engine+string(runtime)+os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON"))))
}
func inputRevision(key, path, visual string) string {
	if visual != path {
		if st, e := os.Stat(visual); e == nil {
			return photoPreviewRevision(key, st)
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func photoPreviewRevision(key string, st os.FileInfo) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key+fmt.Sprint(st.ModTime().UnixNano(), "/", st.Size()))))
}

type hashRow struct {
	FileUID, PhotoUID, FileName, FileHash string
	FileSize                              int64
	FileWidth, FileHeight                 int
	Revision, PackedRevision              string
	Data, Packed                          []byte
}

func decodeDHash(data []byte) ([]byte, bool) {
	var records [][]json.RawMessage
	if json.Unmarshal(data, &records) != nil || len(records) != 1 || len(records[0]) != 2 {
		return nil, false
	}
	var hashes []string
	if json.Unmarshal(records[0][1], &hashes) != nil || len(hashes) != 1 || len(hashes[0]) != 16 {
		return nil, false
	}
	value, e := hex.DecodeString(hashes[0])
	return value, e == nil
}

// The cache key covers the indexed bytes, runtime, and scanner's input revision.
func packedRevision(key, revision string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key+revision)))
}

type previewCode struct {
	filename, fileUID, key, revision, binding string
	value                                     []byte
}

var checkingPreviews atomic.Bool

// Validate older preview-based signatures once per indexed revision, off the
// request path. Only one reader walks the originals at a time. A later query
// can schedule any outstanding rows after a restart or a transient failure.
func verifyPreviews(conf *config.Config, rows []previewCode) {
	if len(rows) == 0 || !checkingPreviews.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer checkingPreviews.Store(false)
		db := conf.Db()
		entries := make([]entity.SimilarityPrint, 0, 64)
		for i, row := range rows {
			value := row.value
			path, err := fs.SafeJoin(conf.OriginalsPath(), row.filename)
			valid := false
			if err == nil {
				if file, e := photoprism.NewMediaFile(path); e == nil {
					if preview, e := file.PreviewImage(); e == nil {
						valid = inputRevision(row.key, path, preview.FileName()) == row.revision
					}
				}
			}
			if !valid {
				// Retry inaccessible or outdated previews after a short cooldown.
				value = make([]byte, 9)
				binary.BigEndian.PutUint64(value[1:], uint64(time.Now().Add(5*time.Minute).Unix()))
			}
			entries = append(entries, entity.SimilarityPrint{Algorithm: packedDHash, FileUID: row.fileUID, Revision: row.binding, Data: value})
			if len(entries) == cap(entries) || i == len(rows)-1 {
				if db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&entries).Error != nil {
					return
				}
				entries = entries[:0]
			}
		}
	}()
}

var blockCache struct {
	sync.Mutex
	version string
	blocks  [4]map[uint16][]int
}

// SearchPairs pages direct positive dHash evidence without publishing matches or changing stacks.
func SearchPairs(ctx context.Context, conf *config.Config, session *entity.Session, q PairQuery) (PairPage, error) {
	return searchPairs(ctx, conf.Db().WithContext(ctx), conf, session, q)
}
func searchPairs(ctx context.Context, db *gorm.DB, conf *config.Config, session *entity.Session, q PairQuery) (PairPage, error) {
	result := PairPage{Pairs: []HashPair{}, SourceReady: q.FileUID == ""}
	if e := q.Validate(); e != nil {
		return result, e
	}

	alg, _ := Find("dhash")
	scope := alg.scope(sourceQuery(db))
	if session != nil {
		scope = search.ScopeVisiblePhotos(scope, session)
	}
	if q.target != "" {
		scope = scope.Where("files.file_uid IN ?", []string{q.FileUID, q.target})
	}
	var rows []hashRow
	err := scope.Joins("LEFT JOIN similarity_prints sp ON sp.file_uid=files.file_uid AND sp.algorithm=?", alg.ID).
		Joins("LEFT JOIN similarity_prints cp ON cp.file_uid=files.file_uid AND cp.algorithm=?", packedDHash).
		Select("files.file_uid,photos.photo_uid,files.file_name,files.file_hash,files.file_size,files.file_width,files.file_height,sp.revision,sp.data,cp.revision AS packed_revision,cp.data AS packed").
		Order("photos.photo_uid,files.file_uid").Scan(&rows).Error
	if err != nil {
		return result, err
	}
	version := fingerprintVersion()
	result.Eligible = len(rows)
	centers, err := stackCenters(db)
	if err != nil {
		return result, err
	}
	distinct, err := loadDistinctPhotos(db)
	if err != nil {
		return result, err
	}
	c := hashCatalog{stack: q.Stack, maximum: q.Maximum, centers: centers, distinct: distinct}
	digest := sha256.New()
	fresh := make([]entity.SimilarityPrint, 0)
	found := false
	sourceIndex := -1
	previous := ""
	pending := make([]previewCode, 0)
	now := uint64(time.Now().Unix())
	for i, r := range rows {
		if i%256 == 0 && ctx.Err() != nil {
			return result, ctx.Err()
		}
		if r.FileUID == q.FileUID {
			found = true
		}
		if r.Revision == "" {
			result.Missing++
			continue
		}
		key := version + r.FileHash
		binding := packedRevision(key, r.Revision)
		var value []byte
		if r.PackedRevision == binding && len(r.Packed) == 8 {
			value = r.Packed
		} else {
			if r.PackedRevision == binding && len(r.Packed) == 9 && binary.BigEndian.Uint64(r.Packed[1:]) > now {
				result.Stale++
				continue
			}
			var ok bool
			value, ok = decodeDHash(r.Data)
			if !ok || r.FileHash == "" {
				result.Stale++
				continue
			}
			if inputRevision(key, "", "") != r.Revision {
				pending = append(pending, previewCode{r.FileName, r.FileUID, key, r.Revision, binding, value})
				result.Verifying++
				continue
			}
			fresh = append(fresh, entity.SimilarityPrint{Algorithm: packedDHash, FileUID: r.FileUID, Revision: binding, Data: value})
		}
		if r.PhotoUID != previous {
			previous = r.PhotoUID
			c.starts = append(c.starts, len(c.codes))
		}
		if r.FileUID == q.FileUID {
			sourceIndex = len(c.codes)
			result.SourceReady = true
		}
		c.owners = append(c.owners, len(c.starts)-1)
		c.codes = append(c.codes, binary.BigEndian.Uint64(value))
		c.files = append(c.files, Item{UID: r.PhotoUID, FileUID: r.FileUID, Name: r.FileName, Kind: "photo", Hash: r.FileHash, Size: r.FileSize, Width: r.FileWidth, Height: r.FileHeight})
		fmt.Fprintln(digest, r.PhotoUID, r.FileUID, r.FileHash, r.Revision)
	}
	if q.FileUID != "" && !found {
		return result, ErrPairSource
	}
	if len(fresh) > 0 {
		if e := db.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(&fresh, 128).Error; e != nil {
			return result, e
		}
	}
	verifyPreviews(conf, pending)
	c.starts = append(c.starts, len(c.codes))
	result.Indexed = len(c.codes)
	snapshot := hex.EncodeToString(digest.Sum(nil))
	// Seek by stable logical IDs so that new signatures do not invalidate later pages.
	// Newly indexed pairs before the cursor are visible on a fresh search.
	token := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("dhash-pairs-v2/%s/%g/%g/%s", q.FileUID, q.Minimum, c.upper(), q.Stack))))
	after := pairPosition{-1, -1}
	native := strings.HasPrefix(q.Cursor, token+".n.")
	if q.Cursor != "" && !native {
		parts := strings.Split(q.Cursor, ".")
		if len(parts) != 3 || parts[0] != token || parts[1] == "" || parts[2] == "" {
			return result, ErrPairCursor
		}
		photos := len(c.starts) - 1
		lookup := func(uid string) int {
			return sort.Search(photos, func(i int) bool { return c.files[c.starts[i]].UID >= uid })
		}
		left := lookup(parts[1])
		after = pairPosition{left, -1}
		if left < photos && c.files[c.starts[left]].UID == parts[1] {
			right := lookup(parts[2])
			if right == photos || c.files[c.starts[right]].UID != parts[2] {
				right--
			}
			after.Right = right
		}
	}
	if !result.SourceReady {
		return result, nil
	}
	if q.Minimum > 87.5 && len(c.codes) >= 128 {
		blockCache.Lock()
		if blockCache.version != snapshot {
			c.indexBlocks()
			blockCache.blocks = c.blocks
			blockCache.version = snapshot
		} else {
			c.blocks = blockCache.blocks
		}
		blockCache.Unlock()
	}
	if q.consume != nil {
		return result, q.consume(&c, sourceIndex)
	}
	var more bool
	if !native {
		result.Pairs, after, more, err = c.page(ctx, q.Minimum, sourceIndex, q.Count, after)
		if more {
			result.Next = fmt.Sprintf("%s.%s.%s", token, c.files[c.starts[after.Left]].UID, c.files[c.starts[after.Right]].UID)
			return result, err
		}
		if err != nil {
			return result, err
		}
	}
	if q.Stack != "unstacked" {
		cursor := ""
		if native {
			cursor = strings.TrimPrefix(q.Cursor, token+".n.")
		}
		result.Next, err = c.nativePage(ctx, &result.Pairs, q, sourceIndex, cursor, token)
	}
	return result, err
}
