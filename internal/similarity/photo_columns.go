package similarity

import (
	"errors"
	"slices"
	"sync"

	"github.com/photoprism/photoprism/pkg/fs"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// One slot per eligible original, indexed in the same stable order as the
// pair cursor. A column belongs to one algorithm and one committed revision.
// Permissions, filesystem checks and review decisions remain request-local.
type photoColumns struct {
	catalog   *photoMatchCatalog
	revisions map[string]string
	preview   map[string]bool
	mu        sync.Mutex
	columns   map[string]*printColumn
	bytes     int
	loading   singleflight.Group
}

type printColumn struct {
	epoch      string
	coverage   PhotoCoverage
	signatures []photoSignature
	size       int
}

const printColumnBudget = 144 << 20

var errColumnBudget = errors.New("photo column exceeds memory budget")

func (p *photoColumns) init(files []photoMatchFile, gs *groupSource) error {
	catalog, err := newPhotoMatchCatalog(files, nil, Filter{Minimum: map[string]float64{"dhash": 90}, Quorum: 1})
	if err != nil {
		return err
	}
	p.catalog = catalog
	p.revisions = make(map[string]string, len(files))
	for _, file := range files {
		uid := file.Item.FileUID
		if file.Item.Hash != "" {
			p.revisions[uid] = gs.revisions[gs.byFile[uid]]
		}
	}
	p.columns = make(map[string]*printColumn)
	return nil
}

func (p *photoColumns) include(files []photoMatchFile, fileID uint, item Item, mime string) []photoMatchFile {
	if p.preview == nil {
		p.preview = make(map[string]bool)
	}
	if mime != "image/jpeg" || fs.FileType(item.Name) != fs.ImageJpeg {
		p.preview[item.FileUID] = true
	}
	return append(files, photoMatchFile{ID: fileID, Item: item})
}

// The whole algorithm occupies a contiguous primary-key range. Ignore other
// media using the prevalidated photo catalog, without a join or a filesort.
func (p *photoColumns) load(db *gorm.DB, id string) (*printColumn, error) {
	epoch, ok := similarityReadEpoch(db, true, id)
	if !ok {
		return nil, errColumnBudget
	}
	return p.loadAt(db, id, epoch)
}

func (p *photoColumns) loadAt(db *gorm.DB, id, epoch string) (*printColumn, error) {
	p.mu.Lock()
	col := p.columns[id]
	p.mu.Unlock()
	if col != nil && col.epoch == epoch {
		return col, nil
	}
	v, err, _ := p.loading.Do(id+"/"+epoch, func() (any, error) {
		query := db.Table("similarity_prints").Select("file_uid,revision,data").Where("algorithm = ?", id)
		rows, err := query.Rows()
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		col := &printColumn{epoch: epoch}
		col.coverage.Eligible = len(p.catalog.files)
		for rows.Next() {
			var uid, revision string
			var data []byte
			if err := rows.Scan(&uid, &revision, &data); err != nil {
				return nil, err
			}
			i, eligible := p.catalog.byFile[uid]
			if !eligible {
				continue
			}
			if revision == "" || revision != p.revisions[uid] {
				col.coverage.Stale++
				continue
			}
			sig, ok := decodePhotoSignature(id, data)
			if !ok {
				col.coverage.Stale++
				continue
			}
			if col.signatures == nil {
				col.signatures = make([]photoSignature, len(p.catalog.files))
				col.size = 24 * len(col.signatures)
			}
			col.signatures[i] = sig
			col.size += cap(sig.data) + 16
			if col.size > printColumnBudget {
				return nil, errColumnBudget
			}
			col.coverage.Indexed++
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		cov := &col.coverage
		cov.Missing = cov.Eligible - cov.Indexed - cov.Stale
		p.mu.Lock()
		defer p.mu.Unlock()
		if old := p.columns[id]; old != nil {
			p.bytes -= old.size
			delete(p.columns, id)
		}
		if p.bytes+col.size <= printColumnBudget {
			p.columns[id] = col
			p.bytes += col.size
		}
		return col, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*printColumn), nil
}

func (p *photoColumns) project(db *gorm.DB, ids []string, inputs *photoInputCache) (*photoSelection, error) {
	cat := *p.catalog
	cat.algorithms = slices.Clone(ids)
	cat.files = slices.Clone(cat.files)
	sel := &photoSelection{catalog: &cat, coverage: make(map[string]*PhotoCoverage, len(ids)), revisions: p.revisions, preview: p.preview, inputs: inputs}
	for _, id := range ids {
		col, err := p.load(db, id)
		if err != nil {
			return nil, err
		}
		cov := col.coverage
		sel.coverage[id] = &cov
		for i, sig := range col.signatures {
			if sig.data == nil {
				continue
			}
			f := &cat.files[i]
			if f.Prints == nil {
				f.Prints = make(map[string]photoSignature, len(ids))
			}
			f.Prints[id] = sig
		}
	}
	return sel, nil
}

func (p *photoColumns) available(db *gorm.DB, id, source string, inputs *photoInputCache) (bool, bool) {
	epoch, ok := similarityReadEpoch(db, true, id)
	if !ok {
		return false, false
	}
	p.mu.Lock()
	col := p.columns[id]
	p.mu.Unlock()
	if col == nil || col.epoch != epoch {
		return false, false
	}
	if col.coverage.Indexed < 2 {
		return false, true
	}
	ready := func(i int) bool {
		if col.signatures[i].data == nil {
			return false
		}
		item := p.catalog.files[i].Item
		if !p.preview[item.FileUID] {
			return true
		}
		revision, verifying := inputs.revision(item, "", false)
		return !verifying && revision != "" && revision == p.revisions[item.FileUID]
	}
	var first string
	if source != "" {
		i, ok := p.catalog.byFile[source]
		if !ok || !ready(i) {
			return false, true
		}
		first = p.catalog.files[i].Item.UID
	}
	for i, file := range p.catalog.files {
		if ready(i) {
			if first == "" {
				first = file.Item.UID
			} else if first != file.Item.UID {
				return true, true
			}
		}
	}
	return false, true
}

// A source pointer is shared only for a matching database and metadata epoch.
// A transaction with a different snapshot takes the original scoped SQL path.
func currentSource(db *gorm.DB) *groupSource {
	token, ok := sourceToken(db)
	if !ok {
		return nil
	}
	pool, err := db.DB()
	if err != nil {
		return nil
	}
	sourceCache.Lock()
	defer sourceCache.Unlock()
	active := sourceCache.current
	if active.pool == pool && active.epoch == token {
		return active.source
	}
	return nil
}
