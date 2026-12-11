package similarity

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
)

type BatchReviewRequest struct {
	Action        string
	Filter        *Filter
	Confirmations int
	Versions      []string
	Pairs         []PhotoStackRequest
}

type BatchReviewResult struct {
	Applied, Skipped int
	Reasons          map[string]int
}

func (r BatchReviewRequest) validate() error {
	if r.Action != reviewStack && r.Action != reviewSequence && r.Action != reviewIgnore && r.Action != reviewDistinct {
		return errors.New("invalid batch review action")
	}
	if r.Filter != nil && len(r.Pairs) == 0 && len(r.Versions) > 0 && len(r.Versions) <= 25 &&
		r.Confirmations > 0 && r.Confirmations <= len(r.Filter.Minimum) {
		return r.Filter.Validate()
	}
	if r.Filter == nil && len(r.Versions) == 0 && len(r.Pairs) > 0 && len(r.Pairs) <= 25 {
		return nil
	}
	return errors.New("select results from one page")
}

// ReviewBatch applies an explicit action to each checked result. A stale result
// is skipped independently, so it cannot change another selected finding.
func ReviewBatch(ctx context.Context, conf *config.Config, session *entity.Session, request BatchReviewRequest, allowAlbum bool) (result BatchReviewResult, albums []*entity.Album, err error) {
	if err = request.validate(); err != nil {
		return
	}
	if request.Action == reviewSequence && !allowAlbum {
		return result, nil, errors.New("sequence unavailable")
	}
	result.Reasons = make(map[string]int)
	record := func(album *entity.Album, err error) {
		if err != nil {
			result.Skipped++
			result.Reasons[err.Error()]++
			return
		}
		result.Applied++
		if album != nil {
			albums = append(albums, album)
		}
	}
	apply := func(tx *gorm.DB, finding reviewFinding) (*entity.Album, error) {
		preview, _, err := applyFinding(tx, session, ReviewRequest{}, finding, allowAlbum, false)
		if err != nil {
			return nil, err
		}
		if preview.Text != nil && preview.Text.needsReview() && (request.Action == reviewStack || request.Action == reviewSequence) {
			return nil, errTextReview
		}
		_, album, err := applyFinding(tx, session, ReviewRequest{Action: request.Action, Revision: preview.Revision}, finding, allowAlbum, false)
		return album, err
	}
	if request.Filter == nil {
		for _, selected := range request.Pairs {
			if err = ctx.Err(); err != nil {
				return
			}
			var album *entity.Album
			pairErr := withPhotoPair(ctx, conf, session, selected, func(tx *gorm.DB, p PhotoPair, centers map[string]string) error {
				var err error
				album, err = apply(tx, reviewFindingForPhotoPair(p, centers))
				return err
			})
			record(album, pairErr)
		}
		return
	}
	err = conf.Db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		page, err := groups(tx, session, *request.Filter, true)
		if err != nil {
			return err
		}
		wanted := make(map[string]Group, len(request.Versions))
		for _, version := range request.Versions {
			wanted[version] = Group{}
		}
		for _, group := range page.Groups {
			if _, ok := wanted[group.Version]; ok {
				wanted[group.Version] = group
			}
		}
		for _, version := range request.Versions {
			if err := ctx.Err(); err != nil {
				return err
			}
			if wanted[version].Version == "" {
				record(nil, errors.New("the finding has changed"))
				continue
			}
			var album *entity.Album
			groupErr := tx.Transaction(func(tx *gorm.DB) error {
				finding := membersForReview(wanted[version], request.Confirmations)
				var err error
				finding.centers, err = stackCenters(tx)
				if err != nil {
					return err
				}
				album, err = apply(tx, finding)
				return err
			})
			delete(wanted, version)
			record(album, groupErr)
		}
		return nil
	})
	if err != nil {
		return BatchReviewResult{}, nil, err
	}
	return
}
