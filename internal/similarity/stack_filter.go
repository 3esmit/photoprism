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

// exactSHA1 retains compatibility with older clients that sent a percentage.
func (f Filter) exactSHA1() Filter {
	if _, ok := f.Minimum["sha1"]; ok {
		minimum := make(map[string]float64, len(f.Minimum))
		for id, value := range f.Minimum {
			minimum[id] = value
		}
		minimum["sha1"] = 100
		f.Minimum = minimum
		maximum := make(map[string]float64, len(f.Maximum)+1)
		for id, value := range f.Maximum {
			maximum[id] = value
		}
		maximum["sha1"] = 100
		f.Maximum = maximum
	}
	return f
}

func saveStack(tx *gorm.DB, members []string, center string) error {
	if err := checkDistinctCombination(tx, members, center); err != nil {
		return err
	}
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
