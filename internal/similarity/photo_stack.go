package similarity

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
)

type PhotoStackRequest struct {
	Filter                                               PhotoPairQuery
	Left, Right, LeftHash, RightHash, Preferred, Version string
}

func StackPhotoPair(ctx context.Context, conf *config.Config, s *entity.Session, r PhotoStackRequest) error {
	return withPhotoPair(ctx, conf, s, r, func(tx *gorm.DB, p PhotoPair, centers map[string]string) error {
		if p.Stacked || p.StackConflict {
			return errors.New("pair or stack changed; search again")
		}
		if r.Preferred != "" && r.Preferred != p.Left.UID && r.Preferred != p.Right.UID {
			return errors.New("invalid preferred photo")
		}
		if reviewImageText(ctx, []Item{p.Left, p.Right}, false).needsReview() {
			return errTextReview
		}
		return saveReviewedStack(tx, s, []Item{p.Left, p.Right}, r.Preferred, centers)
	})
}

func withPhotoPair(ctx context.Context, conf *config.Config, s *entity.Session, r PhotoStackRequest,
	run func(tx *gorm.DB, p PhotoPair, centers map[string]string) error) error {
	q := r.Filter
	q.Cursor = ""
	q.Count = 1
	if r.Version == "" || r.Left == "" || r.Right == "" || r.Left == r.Right || q.FileUID != "" && q.FileUID != r.Left {
		return errors.New("invalid photo pair")
	}
	f, err := q.filter()
	if err != nil {
		return err
	}
	ids := []string{r.Left, r.Right}
	return conf.Db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		alg, _ := Find("dhash")
		scope := alg.scope(sourceQuery(tx)).Where("files.file_uid IN ?", ids)
		if s != nil {
			scope = search.ScopeVisiblePhotos(scope, s)
		}
		var locked []uint
		if err := scope.Order("files.id").Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("files.id", &locked).Error; err != nil {
			return err
		}
		if len(locked) != 2 {
			return ErrPairSource
		}
		algorithms := make([]string, 0, len(f.Minimum))
		for id := range f.Minimum {
			algorithms = append(algorithms, id)
		}
		var revs []string
		if err := tx.Model(&entity.SimilarityPrint{}).Where("file_uid IN ? AND algorithm IN ?", ids, algorithms).Order("algorithm,file_uid").Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("revision", &revs).Error; err != nil {
			return err
		}
		sel, err := loadPhotoSelection(ctx, tx, conf, s, q, f, ids, true)
		if err != nil {
			return err
		}
		defer sel.catalog.close()
		if !sel.sourceReady {
			return errors.New("source signature changed")
		}
		hits, _, _, err := sel.catalog.page(ctx, q.FileUID, photoMatchPosition{}, 1)
		if err != nil {
			return err
		}
		if len(hits) != 1 {
			return errors.New("pair no longer matches the filters")
		}
		p := sel.pair(hits[0], photoFilterKey(q, f))
		if p.Version != r.Version || p.Left.FileUID != r.Left || p.Right.FileUID != r.Right || p.Left.Hash != r.LeftHash || p.Right.Hash != r.RightHash {
			return errors.New("pair or stack changed; search again")
		}
		return run(tx, p, sel.centers)
	})
}

type PhotoBulkResult struct {
	BulkResult
	Coverage map[string]*PhotoCoverage
}

func StackAllPhotoPairs(ctx context.Context, conf *config.Config, s *entity.Session, q PhotoPairQuery) (result PhotoBulkResult, err error) {
	q.Count, q.Cursor = 250, ""
	f, err := q.filter()
	if err != nil {
		return result, err
	}
	err = conf.Db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		sel, err := loadPhotoSelection(ctx, tx, conf, s, q, f, nil, false)
		if err != nil {
			return err
		}
		defer sel.catalog.close()
		result.Coverage = sel.coverage
		if !sel.sourceReady {
			return errors.New("source signatures are unavailable")
		}
		plan := bulkPlan{centers: sel.centers, distinct: sel.catalog.distinct, claimed: make(map[string]bool)}
		var anchor Item
		var witnesses []PhotoMatchPair
		used := make(map[string]bool)
		var pos photoMatchPosition
		flush := func() {
			if len(witnesses) == 0 {
				return
			}
			members := make([]Item, len(witnesses))
			for i, p := range witnesses {
				members[i] = p.Right
			}
			before := len(plan.groups)
			plan.add(anchor, members)
			if len(plan.groups) > before {
				accepted := make(map[string]bool)
				for _, m := range plan.groups[before].Members {
					accepted[m.UID] = true
				}
				for _, p := range witnesses {
					if accepted[p.Right.UID] {
						used[p.Left.FileUID] = true
						used[p.Right.FileUID] = true
					}
				}
			}
			witnesses = nil
		}
		for {
			hits, next, more, err := sel.catalog.page(ctx, q.FileUID, pos, q.Count)
			if err != nil {
				return err
			}
			for _, p := range hits {
				if p.Stacked || p.StackConflict {
					plan.skipped++
					continue
				}
				if anchor.UID != p.Left.UID {
					flush()
					anchor = p.Left
				}
				witnesses = append(witnesses, p)
			}
			if !more {
				break
			}
			pos = next
		}
		flush()
		if err := sel.checkBulkInputs(ctx, tx, conf, s, q, f, used); err != nil {
			return err
		}
		return plan.save(tx, s, &result.BulkResult)
	})
	return
}

// Re-read and lock only the files actually selected for a write. The search
// itself can be long and doesn't hold write locks on the rest of the library.
func (sel *photoSelection) checkBulkInputs(ctx context.Context, tx *gorm.DB, conf *config.Config, s *entity.Session, q PhotoPairQuery, f Filter, used map[string]bool) error {
	ids := make([]string, 0, len(used))
	for id := range used {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	q.FileUID = ""
	for batch := range slices.Chunk(ids, 128) {
		current, err := loadPhotoSelection(ctx, tx, conf, s, q, f, batch, true)
		if err != nil {
			return err
		}
		current.catalog.close()
		for _, id := range batch {
			i, ok := current.catalog.byFile[id]
			if !ok || current.revisions[id] != sel.revisions[id] {
				return errors.New("a file changed during the search")
			}
			a, b := current.catalog.files[i], sel.catalog.files[sel.catalog.byFile[id]]
			if a.Item != b.Item || a.ID != b.ID || len(a.Prints) != len(b.Prints) {
				return errors.New("a file changed during the search")
			}
			for alg, signature := range b.Prints {
				if !bytes.Equal(signature.data, a.Prints[alg].data) {
					return errors.New("a signature changed during the search")
				}
			}
		}
	}
	return nil
}
