package similarity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PhotoPairQuery searches cached visual signatures in a session's visible library.
type PhotoPairQuery struct {
	Algorithms                        []string
	Minimum, Maximum                  map[string]float64
	Quorum, Count                     int
	Stack, FileUID, Cursor, RequestID string
}

func (q PhotoPairQuery) filter() (Filter, error) {
	f := Filter{Minimum: make(map[string]float64), Maximum: q.Maximum, Quorum: q.Quorum, Stack: q.Stack}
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
	centers     map[string]string
	coverage    map[string]*PhotoCoverage
	sourceReady bool
}

// This query returns only active original image files and current parents visible to the session.
func loadPhotoSelection(ctx context.Context, db *gorm.DB, conf *config.Config, s *entity.Session, q PhotoPairQuery, f Filter, only []string, fresh bool) (*photoSelection, error) {
	alg, _ := Find("dhash")
	scope := alg.scope(sourceQuery(db.WithContext(ctx)))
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
	sel := &photoSelection{revisions: make(map[string]string), coverage: make(map[string]*PhotoCoverage), sourceReady: q.FileUID == ""}
	for id := range f.Minimum {
		ids = append(ids, id)
		sel.coverage[id] = &PhotoCoverage{}
	}
	slices.Sort(ids)
	var err error
	if sel.centers, err = stackCenters(db); err != nil {
		return nil, err
	}
	rows, err := scope.Joins("LEFT JOIN similarity_prints sp ON sp.file_uid=files.file_uid AND sp.algorithm IN ?", ids).
		Select("files.id, files.file_uid, photos.photo_uid, files.file_name, COALESCE(files.file_hash,''), COALESCE(files.file_mime,''), COALESCE(files.file_size,0), COALESCE(files.file_width,0), COALESCE(files.file_height,0), COALESCE(sp.algorithm, ''), COALESCE(sp.revision,''), sp.data").
		Order("photos.photo_uid,files.file_uid").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	version := fingerprintVersion()
	root := conf.OriginalsPath()
	var files []photoMatchFile
	var file photoMatchFile
	var encountered bool
	var revision string
	var verifying bool
	var eligible int
	var fileRows int
	finish := func() {
		if file.Item.FileUID == "" {
			return
		}
		if file.Item.FileUID == q.FileUID {
			encountered = true
			sel.sourceReady = len(file.Prints) >= f.Quorum
		}
		if len(file.Prints) >= f.Quorum {
			files = append(files, file)
			sel.revisions[file.Item.FileUID] = revision
		}
	}
	for rows.Next() {
		var id uint
		var item Item
		var algorithm, stored, mime string
		var raw []byte
		if err = rows.Scan(&id, &item.FileUID, &item.UID, &item.Name, &item.Hash, &mime, &item.Size, &item.Width, &item.Height, &algorithm, &stored, &raw); err != nil {
			return nil, err
		}
		if item.FileUID != file.Item.FileUID {
			finish()
			fileRows = 0
			eligible++
			item.Kind = "photo"
			file = photoMatchFile{ID: id, Item: item}
			revision = ""
			verifying = false
		}
		if algorithm == "" {
			continue
		}
		cov := sel.coverage[algorithm]
		if fileRows == 0 && item.Hash != "" {
			revision, verifying = photoInputRevision(root, version, item, mime, fresh)
		}
		fileRows++
		if verifying {
			cov.Verifying++
			continue
		}
		if revision == "" || stored != revision {
			cov.Stale++
			continue
		}
		sig, ok := decodePhotoSignature(algorithm, raw)
		if !ok {
			cov.Stale++
			continue
		}
		if file.Prints == nil {
			file.Prints = make(map[string]photoSignature, len(ids))
		}
		file.Prints[algorithm] = sig
		cov.Indexed++
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	finish()
	if q.FileUID != "" && !encountered {
		return nil, ErrPairSource
	}
	for _, cov := range sel.coverage {
		cov.Eligible = eligible
		cov.Missing = eligible - cov.Indexed - cov.Stale - cov.Verifying
	}
	sel.catalog, err = newPhotoMatchCatalog(files, sel.centers, f)
	return sel, err
}

func photoFilterKey(q PhotoPairQuery, f Filter) string {
	data, _ := json.Marshal([]any{"photo-pairs-v1", q.FileUID, f.Minimum, f.Maximum, f.Quorum, f.Stack})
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
	hits, pos, more, err := sel.catalog.page(ctx, q.FileUID, after, q.Count)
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
