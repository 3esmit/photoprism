package similarity

import (
	"errors"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
)

type distinctPhotos map[string]map[string]bool

func loadDistinctPhotos(db *gorm.DB) (distinctPhotos, error) {
	var rows []entity.SimilarityDistinctPair
	if err := db.Select("left_uid, right_uid").Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make(distinctPhotos)
	for _, row := range rows {
		left, right := row.LeftUID, row.RightUID
		if result[left] == nil {
			result[left] = make(map[string]bool)
		}
		if result[right] == nil {
			result[right] = make(map[string]bool)
		}
		result[left][right], result[right][left] = true, true
	}
	return result, nil
}

func photoIdentity(item Item) string {
	if item.LibraryUID != "" {
		return item.LibraryUID
	}
	return item.UID
}

func (d distinctPhotos) separates(a, b Item) bool {
	return d[photoIdentity(a)][photoIdentity(b)] && (a.Hash == "" || a.Hash != b.Hash)
}

func lockReviewPhotos(tx *gorm.DB, session *entity.Session, ids []string) error {
	var uid []string
	query := tx.Model(&entity.Photo{}).Where("photos.photo_uid IN ?", ids)
	if session != nil {
		query = search.ScopeVisibleSelection(query, session, ids)
	}
	if err := query.Order("photos.photo_uid").Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("photos.photo_uid", &uid).Error; err != nil {
		return err
	}
	if len(uid) != len(ids) {
		return errors.New("a selected photo is no longer available")
	}
	return nil
}

func markDistinctPhotos(tx *gorm.DB, session *entity.Session, edges []pair) error {
	uids := make(map[string]bool)
	entries := make([]entity.SimilarityDistinctPair, 0, len(edges))
	for _, edge := range edges {
		uids[edge.left], uids[edge.right] = true, true
		entries = append(entries, entity.SimilarityDistinctPair{
			LeftUID: edge.left, RightUID: edge.right, ReviewedBy: reviewOwner(session),
		})
	}
	ids := make([]string, 0, len(uids))
	for uid := range uids {
		ids = append(ids, uid)
	}
	if err := lockReviewPhotos(tx, session, ids); err != nil {
		return err
	}
	var rows []entity.SimilarityStackMember
	if err := tx.Where("photo_uid IN ?", ids).Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error; err != nil {
		return err
	}
	current := make(map[string]string, len(rows))
	for _, row := range rows {
		current[row.PhotoUID] = row.CenterUID
	}
	for _, edge := range edges {
		if current[edge.left] != "" && current[edge.left] == current[edge.right] {
			return errors.New("unstack the photos before marking them as distinct")
		}
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(entries, 128).Error
}

// checkDistinctCombination also checks the existing members when extending a stack.
func checkDistinctCombination(tx *gorm.DB, ids []string, center string) error {
	uids := append([]string(nil), ids...)
	if center != "" && !slices.Contains(uids, center) {
		uids = append(uids, center)
	}
	if err := lockReviewPhotos(tx, nil, uids); err != nil {
		return err
	}
	if center != "" {
		var existing []string
		if err := tx.Model(&entity.SimilarityStackMember{}).Where("center_uid = ?", center).
			Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("photo_uid", &existing).Error; err != nil {
			return err
		}
		uids = append(uids, existing...)
	}
	var distinct entity.SimilarityDistinctPair
	found := tx.Where("left_uid IN ? AND right_uid IN ?", uids, uids).
		Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&distinct)
	if found.Error != nil {
		return found.Error
	}
	if found.RowsAffected != 0 {
		return errors.New("the selection contains photos marked as distinct")
	}
	return nil
}
