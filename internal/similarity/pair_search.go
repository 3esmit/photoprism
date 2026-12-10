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

	"golang.org/x/sync/errgroup"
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
	FileUID, Cursor string
	Count           int
}

func (q PairQuery) Validate() error {
	if math.IsNaN(q.Minimum) || q.Minimum < 0 || q.Minimum > 100 || q.Count < 1 || q.Count > 250 || len(q.Cursor) > 160 || len(q.FileUID) > 42 {
		return errors.New("invalid pair search")
	}
	return nil
}

type PairPage struct {
	Pairs                             []HashPair
	Eligible, Indexed, Missing, Stale int
	SourceReady                       bool
	Next                              string
}

func fingerprintVersion() string {
	runtime, _ := os.ReadFile("/opt/photoprism/similarity/runtime.sha256")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(engine+string(runtime)+os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON"))))
}
func inputRevision(key, path, visual string) string {
	if visual != path {
		if st, e := os.Stat(visual); e == nil {
			key += fmt.Sprint(st.ModTime().UnixNano(), "/", st.Size())
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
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

// Import legacy signatures once. A derived entry is bound to the engine,
// indexed content SHA-1 and exact source print revision. It can be discarded.
func (r hashRow) compact(conf *config.Config, version string) ([]byte, *entity.SimilarityPrint) {
	if r.Revision == "" || r.FileHash == "" {
		return nil, nil
	}
	key := version + r.FileHash
	if inputRevision(key, "", "") != r.Revision {
		path, e := fs.SafeJoin(conf.OriginalsPath(), r.FileName)
		if e != nil {
			return nil, nil
		}
		mf, e := photoprism.NewMediaFile(path)
		if e != nil {
			return nil, nil
		}
		preview, e := mf.PreviewImage()
		if e != nil || inputRevision(key, path, preview.FileName()) != r.Revision {
			return nil, nil
		}
	}
	if r.PackedRevision == r.Revision && len(r.Packed) == 8 {
		return r.Packed, nil
	}
	value, ok := decodeDHash(r.Data)
	if !ok {
		return nil, nil
	}
	return value, &entity.SimilarityPrint{Algorithm: packedDHash, FileUID: r.FileUID, Revision: r.Revision, Data: value}
}

var blockCache struct {
	sync.Mutex
	version string
	blocks  [4]map[uint16][]int
}

// SearchPairs pages direct positive dHash evidence without publishing matches or changing stacks.
func SearchPairs(ctx context.Context, conf *config.Config, session *entity.Session, q PairQuery) (PairPage, error) {
	result := PairPage{Pairs: []HashPair{}, SourceReady: q.FileUID == ""}
	if e := q.Validate(); e != nil {
		return result, e
	}
	db := conf.Db().WithContext(ctx)
	alg, _ := Find("dhash")
	scope := alg.scope(sourceQuery(db))
	if session != nil {
		scope = search.ScopeVisiblePhotos(scope, session)
	}
	var rows []hashRow
	err := scope.Joins("LEFT JOIN similarity_prints sp ON sp.file_uid=files.file_uid AND sp.algorithm=?", alg.ID).
		Joins("LEFT JOIN similarity_prints cp ON cp.file_uid=files.file_uid AND cp.algorithm=?", packedDHash).
		Select("files.file_uid,photos.photo_uid,files.file_name,files.file_hash,files.file_size,files.file_width,files.file_height,sp.revision,CASE WHEN cp.revision = sp.revision AND LENGTH(cp.data) = 8 THEN NULL ELSE sp.data END AS data,cp.revision AS packed_revision,cp.data AS packed").
		Order("photos.photo_uid,files.file_uid").Scan(&rows).Error
	if err != nil {
		return result, err
	}
	version := fingerprintVersion()
	type compactRow struct {
		value []byte
		fresh *entity.SimilarityPrint
	}
	values := make([]compactRow, len(rows))
	g, gctx := errgroup.WithContext(ctx)
	for t := 0; t < min(4, len(rows)); t++ {
		g.Go(func() error {
			for i := t; i < len(rows); i += 4 {
				if e := gctx.Err(); e != nil {
					return e
				}
				values[i].value, values[i].fresh = rows[i].compact(conf, version)
			}
			return nil
		})
	}
	if err = g.Wait(); err != nil {
		return result, err
	}
	result.Eligible = len(rows)
	c := hashCatalog{}
	digest := sha256.New()
	fresh := make([]entity.SimilarityPrint, 0)
	found := false
	sourceIndex := -1
	previous := ""
	for i, r := range rows {
		if r.FileUID == q.FileUID {
			found = true
		}
		if values[i].value == nil {
			if r.Revision == "" {
				result.Missing++
			} else {
				result.Stale++
			}
			continue
		}
		if values[i].fresh != nil {
			fresh = append(fresh, *values[i].fresh)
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
		c.codes = append(c.codes, binary.BigEndian.Uint64(values[i].value))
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
	c.starts = append(c.starts, len(c.codes))
	result.Indexed = len(c.codes)
	snapshot := hex.EncodeToString(digest.Sum(nil))
	// Seek by stable logical IDs so that new signatures do not invalidate later pages.
	// Newly indexed pairs before the cursor are visible on a fresh search.
	token := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("dhash-pairs-v1/%s/%g", q.FileUID, q.Minimum))))
	after := pairPosition{-1, -1}
	if q.Cursor != "" {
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
	var more bool
	result.Pairs, after, more, err = c.page(ctx, q.Minimum, sourceIndex, q.Count, after)
	if more {
		result.Next = fmt.Sprintf("%s.%s.%s", token, c.files[c.starts[after.Left]].UID, c.files[c.starts[after.Right]].UID)
	}
	return result, err
}
