package similarity

import (
	"encoding/json"
	"errors"
	"math/bits"
	"os"
	"strconv"

	"github.com/photoprism/photoprism/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The optional MariaDB representation stores exactly one 42-bit code per
// successful photo in a published scan, even when millions of pairs tie.
func compactColorsEnabled(db *gorm.DB) bool {
	return os.Getenv("PHOTOPRISM_SIMILARITY_COLOR_INDEX") == "true" && db.Dialector.Name() == "mysql"
}

type colorRecord struct {
	Generation string
	FileID     uint64 `gorm:"column:file_id"`
	FileUID    string `gorm:"column:file_uid"`
	FileHash   string
	Code       uint64
}

func (colorRecord) TableName() string { return "similarity_color_index" }

func colorCode(data []byte) (uint64, bool) {
	var rows [][]json.RawMessage
	var values []string
	if json.Unmarshal(data, &rows) != nil || len(rows) != 1 || len(rows[0]) != 2 || json.Unmarshal(rows[0][1], &values) != nil || len(values) != 1 || len(values[0]) != 11 {
		return 0, false
	}
	n, err := strconv.ParseUint(values[0], 16, colorWidth)
	return n, err == nil
}

func readPublishedColors(db *gorm.DB, scan entity.SimilarityScan, gs *groupSource) ([]colorItem, error) {
	rows, err := db.Model(&colorRecord{}).Select("file_uid,file_hash,code").Where("generation = ?", scan.Generation).Order("file_id").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	colors := make([]colorItem, 0, len(gs.entries))
	for rows.Next() {
		var uid, hash string
		var code uint64
		if err := rows.Scan(&uid, &hash, &code); err != nil {
			return nil, err
		}
		if i, ok := gs.item(uid); ok && i.Kind == "photo" && hash == i.Hash && code < 1<<colorWidth {
			colors = append(colors, colorItem{Item: i, Code: code})
		}
	}
	return colors, rows.Err()
}

func hasPublishedColors(db *gorm.DB, scan entity.SimilarityScan, visible *gorm.DB) (bool, error) {
	rows, err := db.Table("similarity_color_index AS ci").Joins("JOIN (?) AS v ON v.file_uid=ci.file_uid AND v.file_hash=ci.file_hash", visible).
		Select("ci.code").Where("ci.generation = ?", scan.Generation).Rows()
	if err != nil {
		return false, err
	}
	defer rows.Close()
	seen := map[uint64]bool{}
	for rows.Next() {
		var code uint64
		if err := rows.Scan(&code); err != nil {
			return false, err
		}
		if code >= 1<<colorWidth {
			continue
		}
		if seen[code] {
			return true, nil
		}
		if scan.Minimum < 100 {
			for other := range seen {
				score := 100 * (1 - float64(bits.OnesCount64(code^other))/colorWidth)
				if score > 0 && score >= scan.Minimum {
					return true, nil
				}
			}
		}
		seen[code] = true
	}
	return false, rows.Err()
}

func publishColors(db *gorm.DB, previous string, setting entity.SimilarityScan, records []colorRecord) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var current entity.SimilarityScan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("algorithm = ?", setting.Algorithm).Limit(1).Find(&current).Error; err != nil {
			return err
		}
		if current.Generation != previous {
			return errors.New("another scan has published newer results")
		}
		if len(records) > 0 {
			for i := range records {
				records[i].Generation = setting.Generation
			}
			if err := tx.CreateInBatches(&records, 500).Error; err != nil {
				return err
			}
		}
		if err := tx.Save(&setting).Error; err != nil {
			return err
		}
		if previous == "" {
			return nil
		}
		return tx.Where("generation = ?", previous).Delete(&colorRecord{}).Error
	})
}
