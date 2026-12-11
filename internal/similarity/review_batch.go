package similarity

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
)

type ReviewChoice struct {
	Action, Revision, Preferred string
}

type BatchReviewRequest struct {
	Choices       map[string]ReviewChoice
	Action        string
	Filter        *Filter
	Confirmations int
	Versions      []string
	Pairs         []PhotoStackRequest
}

type BatchReviewResult struct {
	Applied, Skipped  int
	Stacks, Sequences int
	Reasons           map[string]int
}

func (r BatchReviewRequest) validate() error {
	for _, choice := range r.Choices {
		if r.Action != "combine" || (choice.Action != "skip" && ((choice.Action != "default" && choice.Action != reviewStack && choice.Action != reviewSequence) || choice.Revision == "")) {
			return errors.New("invalid review choice")
		}
	}
	if len(r.Choices) > 100 {
		return errors.New("too many choices")
	}
	if r.Action != "combine" && r.Action != reviewStack && r.Action != reviewSequence && r.Action != reviewIgnore && r.Action != reviewDistinct {
		return errors.New("invalid batch review action")
	}
	if r.Filter != nil && len(r.Pairs) == 0 && len(r.Versions) > 0 && len(r.Versions) <= 100 &&
		r.Confirmations > 0 && r.Confirmations <= len(r.Filter.Minimum) {
		return r.Filter.Validate()
	}
	if r.Filter == nil && len(r.Versions) == 0 && len(r.Pairs) > 0 && len(r.Pairs) <= 100 {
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
	var appliedAction string
	record := func(album *entity.Album, err error) {
		if err != nil {
			result.Skipped++
			result.Reasons[err.Error()]++
			return
		}
		result.Applied++
		switch appliedAction {
		case reviewStack:
			result.Stacks++
		case reviewSequence:
			result.Sequences++
		}
		if album != nil {
			albums = append(albums, album)
		}
	}
	apply := func(tx *gorm.DB, finding reviewFinding) (*entity.Album, error) {
		choice := request.Choices[finding.version]
		if choice.Action == "skip" {
			return nil, errors.New("skipped by choice")
		}
		preview, _, err := applyFinding(tx, session, ReviewRequest{}, finding, allowAlbum, false)
		if err != nil {
			return nil, err
		}
		action := request.Action
		if action == "combine" {
			action = preview.Default
			if choice.Action != "" {
				if choice.Revision != preview.Revision {
					return nil, errors.New("the preview has changed")
				}
				if choice.Action != "default" {
					action = choice.Action
				}
			}
			if action == "review" {
				return nil, errTextReview
			}
			if action != reviewStack && action != reviewSequence {
				return nil, errors.New("no eligible combination")
			}
		}
		if preview.Text != nil && preview.Text.needsReview() && (action == reviewStack || action == reviewSequence) {
			return nil, errTextReview
		}
		_, album, err := applyFinding(tx, session, ReviewRequest{Action: action, Revision: preview.Revision, Preferred: choice.Preferred}, finding, allowAlbum, false)
		appliedAction = action
		return album, err
	}
	if request.Filter == nil {
		for _, selected := range request.Pairs {
			if err = ctx.Err(); err != nil {
				return
			}
			if request.Action == "combine" && request.Choices[selected.Version].Action != "skip" {
				if _, _, previewErr := ReviewFinding(ctx, conf, session, ReviewRequest{Pair: &selected}, allowAlbum); previewErr != nil {
					record(nil, previewErr)
					continue
				}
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
	// Warm only the requested visible findings outside the write transaction.
	// The transaction below independently resolves their versions again.
	if request.Action == "combine" {
		wanted := make(map[string]bool, len(request.Versions))
		for _, v := range request.Versions {
			wanted[v] = request.Choices[v].Action != "skip"
		}
		page, e := groups(conf.Db().WithContext(ctx), session, *request.Filter, true)
		if e != nil {
			return result, nil, e
		}
		for _, g := range page.Groups {
			if wanted[g.Version] {
				reviewImageText(ctx, membersForReview(g, request.Confirmations).items, true)
			}
			if err := ctx.Err(); err != nil {
				return result, nil, err
			}
		}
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
