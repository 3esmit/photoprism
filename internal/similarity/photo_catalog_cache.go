package similarity

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"gorm.io/gorm"
)

const (
	photoCatalogBudget = 256 << 20
	photoCatalogTTL    = 3 * time.Minute
)

type photoCatalogKey struct {
	pool                     *sql.DB
	inputs                   *photoInputCache
	owner, algorithms, epoch string
}

// Only the most recent catalog is retained. Its signatures and file order
// are immutable, including while another request replaces the cache entry.
type photoCatalogEntry struct {
	key     photoCatalogKey
	base    *photoSelection
	expires time.Time

	mu    sync.Mutex
	index map[string]*photoBlockIndex
	sizes map[string]int
	bytes int
}

type photoCatalogCache struct {
	mu    sync.Mutex
	entry *photoCatalogEntry
	epoch func(*gorm.DB, bool, ...string) (string, bool)
}

var photoPairReads = photoCatalogCache{epoch: similarityReadEpoch}

// read resolves the catalog version inside the read transaction.
func (cache *photoCatalogCache) read(tx *gorm.DB, conf *config.Config, s *entity.Session, q PhotoPairQuery, f Filter) (*photoSelection, *photoCatalogEntry, error) {
	uncached := func() (*photoSelection, *photoCatalogEntry, error) {
		sel, err := readPhotoSelection(tx, conf, s, q, f, nil, false, nil)
		return sel, nil, err
	}
	if s == nil || !search.PhotoSessionSeesEverything(s) {
		return uncached()
	}
	ids := slices.Sorted(maps.Keys(f.Minimum))
	pool, err := conf.Db().DB()
	epoch, tracked := cache.epoch(tx, true, ids...)
	if err != nil || !tracked {
		return uncached()
	}
	key := photoCatalogKey{pool: pool, owner: reviewOwner(s), inputs: preparePhotoInputs(conf, fingerprintVersion()), algorithms: strings.Join(ids, ","), epoch: epoch}
	cache.mu.Lock()
	entry := cache.entry
	cache.mu.Unlock()
	var pending *photoCatalogEntry
	if entry == nil || entry.key != key || !time.Now().Before(entry.expires) {
		var base *photoSelection
		if gs := currentSource(tx); gs != nil {
			base, err = gs.photos.project(tx, ids, key.inputs)
		}
		if (base == nil && err == nil) || errors.Is(err, errColumnBudget) {
			base, err = readPhotoSelection(tx, conf, s, q, f, nil, false, key.inputs)
		}
		if err != nil {
			return nil, nil, err
		}
		base.catalog.filter = Filter{}
		entry = &photoCatalogEntry{key: key, base: base}
		entry.bytes = entry.catalogBytes()
		if entry.bytes <= photoCatalogBudget {
			pending = entry
		}
	}
	sel, err := entry.view(tx.Statement.Context, q.FileUID, f)
	if err != nil {
		return nil, nil, err
	}
	if sel.centers, err = stackCenters(tx); err != nil {
		return nil, nil, err
	}
	sel.catalog.centers = sel.centers
	return sel, pending, sel.readDecisions(tx, s)
}

// catalogBytes estimates retained heap conservatively, including map buckets, string
// data and the backing arrays of compact and specialized fingerprints.
func (entry *photoCatalogEntry) catalogBytes() int {
	size := 4096
	for _, file := range entry.base.catalog.files {
		item := file.Item
		size += 1024 + len(item.Name) + len(item.FileUID) + len(item.UID) + len(item.Hash)
		for _, sig := range file.Prints {
			size += 96 + cap(sig.data)
		}
		if size > photoCatalogBudget {
			break
		}
	}
	return size
}

// publish rechecks the committed revision outside the snapshot before sharing it.
func (cache *photoCatalogCache) publish(db *gorm.DB, entry *photoCatalogEntry) {
	epoch, ok := cache.epoch(db, true, entry.base.catalog.algorithms...)
	if !ok || epoch != entry.key.epoch {
		return
	}
	cache.mu.Lock()
	entry.expires = time.Now().Add(photoCatalogTTL)
	cache.entry = entry
	cache.mu.Unlock()
	time.AfterFunc(photoCatalogTTL, func() {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if cache.entry != nil && !time.Now().Before(cache.entry.expires) {
			cache.entry = nil
		}
	})
}

// view creates request-local filters, coverage, worker state and file headers.
// Pending originals can become available on the next page without an SQL reload.
func (entry *photoCatalogEntry) view(ctx context.Context, source string, f Filter) (*photoSelection, error) {
	sel := *entry.base
	catalog := *sel.catalog
	sel.catalog = &catalog
	if _, ok := catalog.byFile[source]; source != "" && !ok {
		return nil, ErrPairSource
	}
	catalog.filter = f
	catalog.shared = entry
	sel.coverage = make(map[string]*PhotoCoverage, len(entry.base.coverage))
	for id, cov := range entry.base.coverage {
		copy := *cov
		sel.coverage[id] = &copy
	}
	// Only the slice elements change. Prints and their byte arrays stay immutable.
	catalog.files = slices.Clone(catalog.files)
	for i := range catalog.files {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		file := &catalog.files[i]
		uid := file.Item.FileUID
		if len(file.Prints) > 0 && sel.preview[uid] {
			revision, verifying := sel.inputs.revision(file.Item, "", false)
			if verifying || revision == "" || revision != sel.revisions[uid] {
				for id := range file.Prints {
					cov := sel.coverage[id]
					cov.Indexed--
					if verifying {
						cov.Verifying++
					} else {
						cov.Stale++
					}
				}
				file.Prints = nil
			}
		}
		if len(file.Prints) < f.Quorum {
			file.Prints = nil
		}
	}
	sel.sourceReady = source == "" || len(catalog.files[catalog.byFile[source]].Prints) >= f.Quorum
	return &sel, nil
}

// blockIndex shares only immutable postings for the requested Hamming radius.
// An anchored search can use an existing index without paying to build one.
func (entry *photoCatalogEntry) blockIndex(ctx context.Context, id string, minimum float64, build bool) *photoBlockIndex {
	width := photoHashWidth[id]
	if width == 0 {
		return nil
	}
	entry.mu.Lock()
	index := entry.index[id]
	entry.mu.Unlock()
	if index != nil && index.radius == photoRadius(width, minimum) {
		return index
	}
	if !build {
		return nil
	}
	base := entry.base.catalog
	index = newPhotoBlockIndex(ctx, base.files, base.owners, id, minimum)
	if index == nil || ctx.Err() != nil {
		return nil
	}
	size := 1024
	if index.pdq != nil {
		size += index.pdq.bytes()
	}
	for _, block := range index.blocks {
		size += cap(block.postings) * 8
	}
	if index.exact != nil {
		size += 96 * max(len(base.files), len(index.exact))
		for key, postings := range index.exact {
			size += 32 + len(key) + 8*cap(postings)
		}
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.index == nil {
		entry.index = make(map[string]*photoBlockIndex)
		entry.sizes = make(map[string]int)
	}
	if total := entry.bytes - entry.sizes[id] + size; total <= photoCatalogBudget {
		entry.index[id], entry.sizes[id], entry.bytes = index, size, total
	}
	return index
}
