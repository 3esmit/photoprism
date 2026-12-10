package similarity

import (
	"errors"
	"github.com/photoprism/photoprism/internal/entity"
	"gorm.io/gorm"
)

func validStack(mode string) bool {
	return mode == "" || mode == "all" || mode == "stacked" || mode == "unstacked"
}
func acceptStack(mode string, stacked bool) bool {
	return !(mode == "stacked" && !stacked || mode == "unstacked" && stacked)
}
func sameStack(a, b Item, centers map[string]string) bool {
	return a.UID == b.UID || centers[a.UID] != "" && centers[a.UID] == centers[b.UID]
}
func stackCenters(db *gorm.DB) (map[string]string, error) {
	var rows []entity.SimilarityStackMember
	if err := db.Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make(map[string]string, len(rows))
	for _, row := range rows {
		result[row.PhotoUID] = row.CenterUID
	}
	return result, nil
}
func (f Filter) upper(id string) float64 {
	if hi, ok := f.Maximum[id]; ok {
		return hi
	}
	return 100
}

func saveStack(tx *gorm.DB, members []string, center string) error {
	for _, uid := range members {
		var old entity.SimilarityStackMember
		r := tx.Where("photo_uid = ?", uid).Limit(1).Find(&old)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected > 0 {
			if old.CenterUID != center {
				return errors.New("item already belongs to another stack")
			}
			continue
		}
		if err := tx.Create(&entity.SimilarityStackMember{PhotoUID: uid, CenterUID: center}).Error; err != nil {
			return err
		}
	}
	return nil
}
