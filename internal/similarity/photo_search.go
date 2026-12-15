package similarity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"github.com/photoprism/photoprism/pkg/dsn"
	"github.com/photoprism/photoprism/pkg/fs"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PhotoPairQuery searches cached visual signatures in a session's visible library.
type PhotoPairQuery struct {
	Algorithms                        []string
	Minimum, Maximum                  map[string]float64
	Quorum, Count                     int
	IncludeIgnored                    bool
	Stack, FileUID, Cursor, RequestID string
}

func (q PhotoPairQuery) filter() (Filter, error) {
	f := Filter{Minimum: make(map[string]float64), Maximum: q.Maximum, Quorum: q.Quorum, Stack: q.Stack, IncludeIgnored: q.IncludeIgnored}
	ids := q.Algorithms
	if ids == nil {
		ids = []string{"dhash"}
	}
	if q.Count < 1 || q.Count > 250 || len(ids) == 0 || len(ids) > 20 || len(q.FileUID) > 42 || len(q.Cursor) > 512 || len(q.RequestID) > 64 {
		return f, errors.New("invalid photo pair search")
	}
	for _, id := range ids {
		a, ok := Find(id)
		if !ok || a.Kind != "image" {
			return f, errors.New("select visual photo algorithms")
		}
		if _, ok = f.Minimum[id]; ok {
			return f, errors.New("duplicate algorithm")
		}
		v, ok := q.Minimum[id]
		if !ok {
			v = a.Minimum
		}
		f.Minimum[id] = v
	}
	for id := range q.Minimum {
		if _, ok := f.Minimum[id]; !ok {
			return f, errors.New("minimum for unselected algorithm")
		}
	}
	return f, f.Validate()
}

func (q PhotoPairQuery) Validate() error { _, err := q.filter(); return err }

type PhotoCoverage struct{ Eligible, Indexed, Missing, Stale, Verifying int }
type PhotoPair struct {
	Left, Right                          Item
	Votes                                []Evidence
	Score                                float64
	Version                              string
	Stacked, ExtendsStack, StackConflict bool
}
type PhotoPairPage struct {
	Pairs       []PhotoPair
	Coverage    map[string]*PhotoCoverage
	SourceReady bool
	Next        string
}
type photoSelection struct {
	catalog     *photoMatchCatalog
	revisions   map[string]string
	preview     map[string]bool
	inputs      *photoInputCache
	centers     map[string]string
	coverage    map[string]*PhotoCoverage
	sourceReady bool
}

// loadPhotoSelection keeps metadata, permissions, stacks and signatures on one snapshot.
func loadPhotoSelection(ctx context.Context, db *gorm.DB, conf *config.Config, s *entity.Session, q PhotoPairQuery, f Filter, only []string, fresh bool) (*photoSelection, error) {
	db = db.WithContext(ctx)
	if _, inTransaction := db.Statement.ConnPool.(gorm.TxCommitter); inTransaction {
		// Both the bulk plan and the final locking reads bypass shared data.
		return readPhotoSelection(db, conf, s, q, f, only, fresh, nil)
	}
	var opts *sql.TxOptions
	if dsn.DialectFromDriver(db.Dialector.Name()) != dsn.DialectSQLite {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	var sel *photoSelection
	var pending *photoCatalogEntry
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		if !fresh && len(only) == 0 {
			sel, pending, err = photoPairReads.read(tx, conf, s, q, f)
		} else {
			sel, err = readPhotoSelection(tx, conf, s, q, f, only, fresh, nil)
		}
		return err
	}, opts)
	if err == nil && pending != nil {
		photoPairReads.publish(db, pending)
	}
	return sel, err
}

// readPhotoSelection reads scoped files and prints. A non-nil inputs argument
// builds a reusable snapshot, with file availability checked in each request.
func readPhotoSelection(db *gorm.DB, conf *config.Config, s *entity.Session, q PhotoPairQuery, f Filter, only []string, fresh bool, inputs *photoInputCache) (*photoSelection, error) {
	alg, _ := Find("dhash")
	scope := alg.scope(sourceQuery(db))
	if s != nil {
		scope = search.ScopeVisiblePhotos(scope, s)
	}
	if len(only) > 0 {
		scope = scope.Where("files.file_uid IN ?", only)
		if fresh {
			scope = scope.Clauses(clause.Locking{Strength: "UPDATE"})
		}
	}
	ids := make([]string, 0, len(f.Minimum))
	sel := &photoSelection{revisions: make(map[string]string), preview: make(map[string]bool), coverage: make(map[string]*PhotoCoverage), sourceReady: q.FileUID == ""}
	for id := range f.Minimum {
		ids = append(ids, id)
		sel.coverage[id] = &PhotoCoverage{}
	}
	slices.Sort(ids)
	var err error
	if inputs == nil {
		if sel.centers, err = stackCenters(db); err != nil {
			return nil, err
		}
	}
	// Project file metadata once. A multi-algorithm join followed by ORDER BY
	// can otherwise force MariaDB to sort BLOBs and repeatedly scan prints.
	type candidate struct {
		file               photoMatchFile
		mime, revision     string
		checked, verifying bool
	}
	var candidates []candidate
	var fileUIDs []string
	byUID := make(map[string]int)
	readMetadata := func() error {
		rows, err := scope.Select("files.id, files.file_uid, photos.photo_uid, files.file_name, COALESCE(files.file_hash,''), COALESCE(files.file_mime,''), COALESCE(files.file_size,0), COALESCE(files.file_width,0), COALESCE(files.file_height,0)").Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row candidate
			item := &row.file.Item
			if err = rows.Scan(&row.file.ID, &item.FileUID, &item.UID, &item.Name, &item.Hash, &row.mime, &item.Size, &item.Width, &item.Height); err != nil {
				return err
			}
			if _, exists := byUID[item.FileUID]; exists {
				continue
			}
			item.Kind = "photo"
			byUID[item.FileUID] = len(candidates)
			fileUIDs = append(fileUIDs, item.FileUID)
			candidates = append(candidates, row)
		}
		return rows.Err()
	}
	if err = readMetadata(); err != nil {
		return nil, err
	}
	if _, ok := byUID[q.FileUID]; q.FileUID != "" && !ok {
		return nil, ErrPairSource
	}
	slices.Sort(fileUIDs)
	sel.inputs = inputs
	if sel.inputs == nil {
		sel.inputs = preparePhotoInputs(conf, fingerprintVersion())
	}
	readBatch := func(algorithm string, fileBatch []string) error {
		// Both columns of the composite primary key are constrained. The
		// bounded list contains only files admitted by the session's scope.
		query := db.Table("similarity_prints").Select("file_uid, revision, data").Where("algorithm = ? AND file_uid IN ?", algorithm, fileBatch)
		if fresh && len(only) > 0 {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		rows, err := query.Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		cov := sel.coverage[algorithm]
		for rows.Next() {
			var uid, stored string
			var raw []byte
			if err = rows.Scan(&uid, &stored, &raw); err != nil {
				return err
			}
			pos, ok := byUID[uid]
			if !ok {
				continue
			}
			row := &candidates[pos]
			if !row.checked {
				row.checked = true
				if inputs != nil && row.file.Item.Hash != "" {
					// The extractor hashes original bytes. Filesystem checks can
					// still withhold this vote when the snapshot is used.
					row.revision = inputRevision(inputs.version+row.file.Item.Hash, "", "")
				} else if row.file.Item.Hash != "" {
					row.revision, row.verifying = sel.inputs.revision(row.file.Item, row.mime, fresh)
				}
			}
			if row.verifying {
				cov.Verifying++
				continue
			}
			if row.revision == "" || stored != row.revision {
				cov.Stale++
				continue
			}
			sig, ok := decodePhotoSignature(algorithm, raw)
			if !ok {
				cov.Stale++
				continue
			}
			if row.file.Prints == nil {
				row.file.Prints = make(map[string]photoSignature)
			}
			row.file.Prints[algorithm] = sig
			cov.Indexed++
		}
		return rows.Err()
	}
	// 512 stays under SQLite's historical parameter limit and MariaDB's
	// default threshold for materializing a large IN list as a temporary table.
	const batchSize = 512
	printed := ids
	if !fresh && len(fileUIDs) > batchSize {
		// A loose index scan reads only algorithm names. Avoid probing every
		// eligible file for an algorithm that has never produced a signature.
		printed = nil
		if err = db.Table("similarity_prints").Distinct("algorithm").Where("algorithm IN ?", ids).Pluck("algorithm", &printed).Error; err != nil {
			return nil, err
		}
	}
	for _, algorithm := range printed {
		for batch := range slices.Chunk(fileUIDs, batchSize) {
			if err = readBatch(algorithm, batch); err != nil {
				return nil, err
			}
		}
	}
	for _, cov := range sel.coverage {
		cov.Eligible = len(candidates)
		cov.Missing = cov.Eligible - cov.Indexed - cov.Stale - cov.Verifying
	}
	files := make([]photoMatchFile, 0, len(candidates))
	for i := range candidates {
		row := &candidates[i]
		if inputs == nil && len(row.file.Prints) < f.Quorum {
			continue
		}
		uid := row.file.Item.FileUID
		files = append(files, row.file)
		sel.revisions[uid] = row.revision
		if len(row.file.Prints) > 0 && (row.mime != "image/jpeg" || fs.FileType(row.file.Item.Name) != fs.ImageJpeg) {
			sel.preview[uid] = true
		}
		if uid == q.FileUID {
			sel.sourceReady = true
		}
	}
	sel.catalog, err = newPhotoMatchCatalog(files, sel.centers, f)
	if inputs != nil || err != nil {
		return sel, err
	}
	return sel, sel.readDecisions(db, s)
}

// readDecisions applies current user and library exclusions to a request.
func (sel *photoSelection) readDecisions(db *gorm.DB, s *entity.Session) error {
	var err error
	sel.catalog.excluded, err = reviewDecisions(db, s, sel.catalog.filter.IncludeIgnored)
	if err == nil {
		sel.catalog.distinct, err = loadDistinctPhotos(db)
	}
	return err
}

func photoFilterKey(q PhotoPairQuery, f Filter) string {
	inputs := []any{"photo-pairs-v1", q.FileUID, f.Minimum, f.Maximum, f.Quorum, f.Stack}
	if q.IncludeIgnored {
		inputs = append(inputs, q.IncludeIgnored)
	}
	data, _ := json.Marshal(inputs)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func photoCursor(key string, p photoMatchPosition) string {
	data, _ := json.Marshal(p)
	return key + "." + base64.RawURLEncoding.EncodeToString(data)
}

func parsePhotoCursor(cursor, key string) (p photoMatchPosition, err error) {
	if cursor == "" {
		return p, nil
	}
	first, tail, ok := strings.Cut(cursor, ".")
	if !ok || first != key {
		return p, ErrPairCursor
	}
	data, err := base64.RawURLEncoding.DecodeString(tail)
	if err != nil || json.Unmarshal(data, &p) != nil || p.Left == "" || p.Right == "" {
		return p, ErrPairCursor
	}
	return p, nil
}

func (s *photoSelection) pair(pair PhotoMatchPair, key string) PhotoPair {
	p := PhotoPair{Left: pair.Left, Right: pair.Right, Votes: pair.Evidence, Stacked: pair.Stacked, StackConflict: pair.StackConflict, ExtendsStack: pair.ExtendsStack}
	for _, v := range p.Votes {
		p.Score += v.Score
	}
	p.Score /= float64(len(p.Votes))
	// The version binds the review to the exact physical files, votes, inputs and memberships.
	data, _ := json.Marshal([]any{key, p, s.revisions[p.Left.FileUID], s.revisions[p.Right.FileUID], s.centers[p.Left.UID], s.centers[p.Right.UID]})
	p.Version = fmt.Sprintf("%x", sha256.Sum256(data))
	return p
}

func SearchPhotoPairs(ctx context.Context, conf *config.Config, s *entity.Session, q PhotoPairQuery) (PhotoPairPage, error) {
	out := PhotoPairPage{Pairs: []PhotoPair{}}
	f, err := q.filter()
	if err != nil {
		return out, err
	}
	key := photoFilterKey(q, f)
	after, err := parsePhotoCursor(q.Cursor, key)
	if err != nil {
		return out, err
	}
	sel, err := loadPhotoSelection(ctx, conf.Db(), conf, s, q, f, nil, false)
	if err != nil {
		return out, err
	}
	defer sel.catalog.close()
	out.SourceReady, out.Coverage = sel.sourceReady, sel.coverage
	if !out.SourceReady {
		return out, nil
	}
	hits, pos, more, err := sel.verifiedPage(ctx, q.FileUID, after, q.Count)
	out.SourceReady = sel.sourceReady
	if err != nil {
		return out, err
	}
	for _, hit := range hits {
		out.Pairs = append(out.Pairs, sel.pair(hit, key))
	}
	if more {
		out.Next = photoCursor(key, pos)
	}
	return out, nil
}
