package similarity

import (
	"context"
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

type colorProjection struct {
	generation string
	files      []colorItem
	neighbors  map[uint64][]uint64
}

// Enumerate each distinct signature's close neighbors once per generation.
// Keep small domains and wider thresholds on the exhaustive path.
func nearbyColors(ctx context.Context, files []colorItem) map[uint64][]uint64 {
	codes := make(map[uint64][]uint64)
	for _, c := range files {
		codes[c.Code] = nil
	}
	if len(codes) < 1000 || len(codes) > 50000 {
		return nil
	}
	band := newColorBand(Filter{Minimum: map[string]float64{"colorhash": 94}})
	total := 0
	for code := range codes {
		if ctx.Err() != nil {
			return nil
		}
		neighbors := make([]uint64, 0, 8)
		for _, mask := range band.masks {
			if _, ok := codes[code^mask]; ok {
				neighbors = append(neighbors, code^mask)
			}
		}
		total += cap(neighbors)
		if total > 3000000 {
			return nil
		}
		codes[code] = neighbors
	}
	return codes
}

func (gs *groupSource) colorIndex(db *gorm.DB, scan entity.SimilarityScan) (*colorProjection, error) {
	gs.mu.Lock()
	current := gs.colors
	gs.mu.Unlock()
	if current != nil && current.generation == scan.Generation {
		return current, nil
	}
	files, err := readPublishedColors(db, scan, gs)
	if err != nil {
		return nil, err
	}
	index := &colorProjection{generation: scan.Generation, files: files}
	if gs.shared {
		index.neighbors = nearbyColors(db.Statement.Context, files)
		gs.mu.Lock()
		gs.colors = index
		gs.mu.Unlock()
	}
	return index, nil
}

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

func hasPublishedColors(db *gorm.DB, scan entity.SimilarityScan, visible *gorm.DB, gs *groupSource) (bool, error) {
	query := db.Table("similarity_color_index AS ci")
	if gs == nil {
		query = query.Joins("JOIN (?) AS v ON v.file_uid=ci.file_uid AND v.file_hash=ci.file_hash", visible)
	}
	rows, err := query.Select("ci.file_uid,ci.file_hash,ci.code").Where("ci.generation = ?", scan.Generation).Rows()
	if err != nil {
		return false, err
	}
	defer rows.Close()
	seen := map[uint64]bool{}
	for rows.Next() {
		var code uint64
		var uid, hash string
		if err := rows.Scan(&uid, &hash, &code); err != nil {
			return false, err
		}
		if gs != nil {
			if item, ok := gs.item(uid); !ok || item.Hash != hash || item.Kind != "photo" {
				continue
			}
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
