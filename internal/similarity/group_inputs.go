package similarity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

type groupSource struct {
	colors    *colorProjection
	photos    photoColumns
	entries   []Item
	byFile    map[string]int
	byHash    map[string]int
	revisions []string
	copies    []entity.Duplicate
	shared    bool
	mu        sync.Mutex
	loaded    map[string]*edgeList
	budget    int
	pending   singleflight.Group
}

type sourceEntry struct {
	pool   *sql.DB
	epoch  string
	source *groupSource
}

var sourceCache struct {
	sync.Mutex
	current sourceEntry
	loading singleflight.Group
}

func (gs *groupSource) item(id string) (Item, bool) {
	idx, ok := gs.byFile[id]
	if !ok {
		return Item{}, false
	}
	return gs.entries[idx], true
}

func (gs *groupSource) hasExact(kind string) bool {
	for _, copy := range gs.copies {
		i, ok := gs.byHash[copy.FileHash]
		if !ok || copy.FileHash == "" {
			continue
		}
		original := gs.entries[i]
		if (kind == "all" || original.Kind == kind) && original.Name != copy.FileName {
			return true
		}
	}
	seen := make(map[string]bool, len(gs.byHash))
	for _, item := range gs.entries {
		if item.Hash == "" || kind != "all" && item.Kind != kind {
			continue
		}
		if seen[item.Hash] {
			return true
		}
		seen[item.Hash] = true
	}
	return false
}

// Load permissions and file ordering once. The two indexes and the compact
// adjacency lists refer to the exact same immutable slice of originals.
func readGroupSource(db *gorm.DB, session *entity.Session, full bool, withCopies bool) (*groupSource, error) {
	q := sourceQuery(db)
	if session != nil {
		q = search.ScopeVisiblePhotos(q, session)
	}
	rows, err := q.Select("files.file_uid,files.photo_uid,files.file_name,COALESCE(files.file_hash,''),files.media_type,COALESCE(files.file_size,0),COALESCE(files.file_width,0),COALESCE(files.file_height,0),files.id,COALESCE(files.file_mime,''),photos.photo_uid,photos.photo_type").Order("CASE WHEN files.media_type = photos.photo_type THEN 0 ELSE 1 END,files.file_primary DESC,files.id").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	gs := &groupSource{byFile: make(map[string]int), byHash: make(map[string]int), loaded: make(map[string]*edgeList)}
	version := fingerprintVersion()
	var photos []photoMatchFile
	project := session == nil && full && withCopies
	for rows.Next() {
		var i Item
		var id uint
		var mime, uid, parent string
		if err := rows.Scan(&i.FileUID, &i.UID, &i.Name, &i.Hash, &i.Kind, &i.Size, &i.Width, &i.Height, &id, &mime, &uid, &parent); err != nil {
			return nil, err
		}
		i.Kind = kindOf(i.Kind)
		idx := len(gs.entries)
		gs.byFile[i.FileUID] = idx
		if _, ok := gs.byHash[i.Hash]; !ok {
			gs.byHash[i.Hash] = idx
		}
		gs.entries = append(gs.entries, i)
		gs.revisions = append(gs.revisions, inputRevision(version+i.Hash, "", ""))
		if project && i.Kind == "photo" && (parent == "image" || parent == "raw") {
			i.UID = uid
			photos = gs.photos.include(photos, id, i, mime)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if withCopies && full {
		err = db.Select("file_hash,file_root,file_name").Where("file_root = ?", entity.RootOriginals).Find(&gs.copies).Error
	}
	if project && err == nil {
		err = gs.photos.init(photos, gs)
	}
	return gs, err
}

// Only the preload and explicitly unrestricted requests use this shared index.
func sharedSource(db *gorm.DB) (*groupSource, error) {
	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	token, tracked := sourceToken(db)
	if !tracked {
		return nil, nil
	}
	sourceCache.Lock()
	active := sourceCache.current
	sourceCache.Unlock()
	if active.pool == pool && active.epoch == token && active.source != nil {
		return active.source, nil
	}
	v, err, _ := sourceCache.loading.Do(fmt.Sprintf("%p/%s", pool, token), func() (any, error) {
		gs, err := readGroupSource(db, nil, true, true)
		if err == nil && len(gs.entries) <= 300000 {
			if now, ok := sourceToken(db); ok && now == token {
				gs.shared = true
				sourceCache.Lock()
				sourceCache.current = sourceEntry{pool, token, gs}
				sourceCache.Unlock()
			}
		}
		return gs, err
	})
	if err != nil {
		return nil, err
	}
	return v.(*groupSource), nil
}

func sourceToken(db *gorm.DB) (string, bool) {
	return readRevisionTokens(db, []string{"ready", "files", "photos", "duplicates"})
}

func groupInputs(db *gorm.DB, s *entity.Session, sha1 bool) (*groupSource, error) {
	full := search.PhotoSessionSeesEverything(s)
	if _, tx := db.Statement.ConnPool.(gorm.TxCommitter); full && !tx {
		if gs, err := sharedSource(db); err != nil || gs != nil {
			return gs, err
		}
	}
	return readGroupSource(db, s, full, sha1)
}

type compactEdge struct {
	left, right   uint32
	score, native float64
	detail        uint32
}
type edgeList struct {
	edges     []compactEdge
	details   []string
	discarded bool
}

func (gs *groupSource) edgesFor(db *gorm.DB, scan entity.SimilarityScan) (*edgeList, error) {
	gs.mu.Lock()
	edges := gs.loaded[scan.Generation]
	gs.mu.Unlock()
	if edges != nil {
		return edges, nil
	}
	v, err, _ := gs.pending.Do(scan.Generation, func() (any, error) {
		result := &edgeList{}
		details := make(map[string]uint32)
		alg, _ := Find(scan.Algorithm)
		err := streamGroupMatches(db, scan, scan.Minimum, 100, func(m entity.SimilarityMatch) error {
			a, b, ok, discard := gs.checkMatch(alg, m)
			result.discarded = result.discarded || discard
			if !ok {
				return nil
			}
			if len(result.edges) >= 1200000 || len(details) > 50000 {
				return errOversizeIndex
			}
			key, ok := details[m.Detail]
			if !ok {
				key = uint32(len(details))
				details[m.Detail] = key
				result.details = append(result.details, m.Detail)
			}
			result.edges = append(result.edges, compactEdge{uint32(a), uint32(b), m.Score, m.Native, key})
			return nil
		})
		if err != nil {
			return nil, err
		}
		gs.mu.Lock()
		defer gs.mu.Unlock()
		size := cap(result.edges)*32 + len(details)*600
		if gs.budget+size <= 185<<20 {
			gs.loaded[scan.Generation] = result
			gs.budget += size
		}
		return result, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*edgeList), nil
}

var errOversizeIndex = errors.New("match generation exceeds the in-memory index budget")

func (gs *groupSource) checkMatch(alg Algorithm, m entity.SimilarityMatch) (int, int, bool, bool) {
	i, ok := gs.byFile[m.LeftUID]
	j, found := gs.byFile[m.RightUID]
	if !ok || !found {
		return 0, 0, false, false
	}
	a, b := gs.entries[i], gs.entries[j]
	if a.Hash != m.LeftHash || b.Hash != m.RightHash || !alg.accepts(a.Kind, b.Kind) {
		return 0, 0, false, false
	}
	if (alg.Kind == "image" || alg.Kind == "photo-in-video") && (a.Kind == "photo" && !jpegOriginal(a.Name) || b.Kind == "photo" && !jpegOriginal(b.Name)) {
		left, right := gs.revisions[i], gs.revisions[j]
		if m.Inputs != pairInputs(left, right) {
			return 0, 0, false, true
		}
	}
	return i, j, true, false
}

// Stream the selected columns. A frame match above the requested ceiling
// can have a secondary hit inside it, so that comparator applies its own cap.
func streamGroupMatches(db *gorm.DB, scan entity.SimilarityScan, lo, hi float64, visit func(entity.SimilarityMatch) error) error {
	rows, err := db.Table("similarity_matches").Select("left_uid,right_uid,COALESCE(left_hash,''),COALESCE(right_hash,''),COALESCE(inputs,''),score,COALESCE(native,0),COALESCE(detail,'')").Where("generation = ? AND score BETWEEN ? AND ?", scan.Generation, lo, hi).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		m := entity.SimilarityMatch{Generation: scan.Generation, Algorithm: scan.Algorithm}
		if err := rows.Scan(&m.LeftUID, &m.RightUID, &m.LeftHash, &m.RightHash, &m.Inputs, &m.Score, &m.Native, &m.Detail); err != nil {
			return err
		}
		if err := visit(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

// WarmGroupInputs prepares the common photo indexes off the HTTP request
// path. No user decisions or search results are computed in the background.
func WarmGroupInputs(db *gorm.DB) {
	if os.Getenv("PHOTOPRISM_SIMILARITY_READ_CACHE") != "true" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	db = db.WithContext(ctx)
	gs, err := sharedSource(db)
	if err != nil || gs == nil || !gs.shared {
		return
	}
	var scans []entity.SimilarityScan
	if db.Where("generation <> ''").Find(&scans).Error != nil {
		return
	}
	priority := []string{"pdq", "dhash", "phash", "dhash-v", "blockhash", "lib-mh", "lib-dct", "cv-phash", "blockmean-1", "blockmean-0", "cv-average", "phash-simple", "ahash"}
	// The photo tab can search partial scans, before a generation is published.
	// Warm columns independently so that a missing algorithm never blocks the page.
	var warming sync.WaitGroup
	warming.Add(1)
	defer warming.Wait()
	go func() {
		defer warming.Done()
		for _, a := range Catalog {
			if a.Kind != "image" {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			_, _ = gs.photos.load(db, a.ID)
		}
	}()
	for _, id := range priority {
		for _, scan := range scans {
			if scan.Algorithm == id {
				_, _ = gs.edgesFor(db, scan)
			}
			if ctx.Err() != nil {
				return
			}
		}
	}
	if compactColorsEnabled(db) {
		for _, scan := range scans {
			if scan.Algorithm == "colorhash" {
				_, _ = gs.colorIndex(db, scan)
			}
		}
	}
}
