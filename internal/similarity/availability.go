package similarity

import (
	"context"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"gorm.io/gorm"
)

var photoTypes = []string{"image", "raw"}
var videoTypes = []string{"video", "animated", "live"}

func availableFiles(db *gorm.DB, s *entity.Session, types []string) *gorm.DB {
	q := sourceQuery(db)
	if s != nil {
		q = search.ScopeVisiblePhotos(q, s)
	}
	if len(types) > 0 {
		q = q.Where("files.media_type IN ?", types)
	}
	return q
}

func hasRow(q *gorm.DB) (bool, error) {
	var one []int
	err := q.Select("1").Limit(1).Scan(&one).Error
	return len(one) > 0, err
}

// GroupAlgorithms probes the same published generation and file hashes as
// Groups. An empty completed scan or an unpublished generation has no evidence.
func GroupAlgorithms(db *gorm.DB, s *entity.Session, kind string) ([]string, error) {
	ids := []string{}
	var gs *groupSource
	if s != nil && search.PhotoSessionSeesEverything(s) {
		gs = currentSource(db)
	}
	types := map[string][]string{"photo": photoTypes, "video": videoTypes, "audio": {"audio"}}[kind]
	files := func(types []string) *gorm.DB {
		return availableFiles(db, s, types).Select("files.file_uid,files.file_hash,files.file_name,files.media_type")
	}
	if gs != nil && kind != "photo-in-video" {
		if gs.hasExact(kind) {
			ids = append(ids, "sha1")
		}
	} else if kind != "photo-in-video" {
		// A duplicate path can refer to the only indexed file with this hash.
		exact := files(types).Where("files.file_hash <> ''")
		found := false
		var err error
		if search.PhotoSessionSeesEverything(s) {
			found, err = hasRow(exact.Session(&gorm.Session{}).Joins("JOIN duplicates AS d ON d.file_hash = files.file_hash AND d.file_root = ? AND d.file_name <> files.file_name", entity.RootOriginals))
			if err != nil {
				return nil, err
			}
		}
		if !found {
			found, err = hasRow(exact.Group("files.file_hash").Having("COUNT(DISTINCT files.file_uid) > 1"))
			if err != nil {
				return nil, err
			}
		}
		if found {
			ids = append(ids, "sha1")
		}
	}
	var scans []entity.SimilarityScan
	if err := db.Where("generation <> ''").Find(&scans).Error; err != nil {
		return nil, err
	}
	for _, scan := range scans {
		a, ok := Find(scan.Algorithm)
		if !ok || a.ID == "sha1" {
			continue
		}
		var allowed []string
		switch a.Kind {
		case "image", "file", "text":
			if kind != "all" && kind != "photo" {
				continue
			}
			allowed = photoTypes
		case "video":
			if kind != "all" && kind != "video" {
				continue
			}
			allowed = videoTypes
		case "audio":
			if kind != "all" && kind != "audio" && !(kind == "video" && a.ID == a.extractor()) {
				continue
			}
			allowed = types
			if a.ID != a.extractor() {
				allowed = []string{"audio"}
			}
		case "photo-in-video":
			if kind != "all" && kind != "photo-in-video" {
				continue
			}
		}
		visible := files(allowed)
		if a.ID == "colorhash" && compactColorsEnabled(db) {
			found, err := hasPublishedColors(db, scan, visible, gs)
			if err != nil {
				return nil, err
			}
			if found {
				ids = append(ids, a.ID)
			}
			continue
		}
		if gs != nil && a.Kind == "image" {
			gs.mu.Lock()
			edges := gs.loaded[scan.Generation]
			gs.mu.Unlock()
			if edges != nil && len(edges.edges) > 0 {
				ids = append(ids, a.ID)
				continue
			}
		}
		q := db.Table("similarity_matches AS m").Where("m.generation = ? AND m.algorithm = ?", scan.Generation, a.ID).
			Joins("JOIN (?) AS l ON l.file_uid = m.left_uid AND l.file_hash = m.left_hash", visible).
			Joins("JOIN (?) AS r ON r.file_uid = m.right_uid AND r.file_hash = m.right_hash", visible).
			Where("m.left_uid <> m.right_uid")
		if a.Kind == "photo-in-video" {
			q = q.Where("(l.media_type IN ? AND r.media_type IN ?) OR (l.media_type IN ? AND r.media_type IN ?)", photoTypes, videoTypes, videoTypes, photoTypes)
		}
		found, err := hasRow(q)
		if err != nil {
			return nil, err
		}
		if found {
			ids = append(ids, a.ID)
		}
	}
	return ids, nil
}

// PhotoAlgorithms stops as soon as two distinct visible photos have usable
// signatures. Direct search can use these before the scanner publishes matches.
func PhotoAlgorithms(ctx context.Context, conf *config.Config, s *entity.Session, source string) ([]string, error) {
	db := conf.Db().WithContext(ctx)
	var gs *groupSource
	if s != nil && search.PhotoSessionSeesEverything(s) {
		gs = currentSource(db)
	}
	inputs := preparePhotoInputs(conf, fingerprintVersion())
	ids := []string{}
	for _, a := range Catalog {
		if a.Kind != "image" {
			continue
		}
		if gs != nil {
			if present, ok := gs.photos.available(db, a.ID, source, inputs); ok {
				if present {
					ids = append(ids, a.ID)
				}
				continue
			}
		}
		rows := func(file, exclude string) (string, error) {
			q := a.scope(availableFiles(db, s, nil)).Joins("JOIN similarity_prints AS p ON p.file_uid = files.file_uid AND p.algorithm = ?", a.ID).
				Where("files.file_hash <> ''")
			if file != "" {
				q = q.Where("files.file_uid = ?", file)
			}
			if exclude != "" {
				q = q.Where("photos.photo_uid <> ?", exclude)
			}
			// Page by the print primary key. A driver may otherwise buffer every
			// signature before the first row can be inspected.
			var after string
			for {
				// For unrestricted searches MariaDB may sort the entire visible library
				// before applying LIMIT. First take a small range from the print index,
				// then join only those keys to the scoped file metadata.
				window := q.Session(&gorm.Session{})
				var keys []string
				bounded := file == "" && (s == nil || search.PhotoSessionSeesEverything(s))
				if bounded {
					err := db.Table("similarity_prints").Where("algorithm = ? AND file_uid > ?", a.ID, after).Order("file_uid").Limit(32).Pluck("file_uid", &keys).Error
					if err != nil {
						return "", err
					}
					if len(keys) == 0 {
						return "", nil
					}
					window = window.Where("p.file_uid IN ?", keys)
				}
				var batch []struct {
					FileUID, PhotoUID, FileName, FileHash, FileMime, Revision string
					Data                                                      []byte
				}
				err := window.Select("p.file_uid,photos.photo_uid,files.file_name,files.file_hash,COALESCE(files.file_mime,'') AS file_mime,p.revision,p.data").
					Where("p.file_uid > ?", after).Order("p.file_uid").Limit(32).Scan(&batch).Error
				if err != nil {
					return "", err
				}
				for _, r := range batch {
					revision, verifying := inputs.revision(Item{Name: r.FileName, Hash: r.FileHash}, r.FileMime, false)
					if !verifying && revision != "" && r.Revision == revision {
						if _, ok := decodePhotoSignature(a.ID, r.Data); ok {
							return r.PhotoUID, nil
						}
					}
				}
				if bounded {
					if len(keys) < 32 {
						return "", nil
					}
					after = keys[len(keys)-1]
				} else {
					if len(batch) < 32 {
						return "", nil
					}
					after = batch[len(batch)-1].FileUID
				}
			}
		}
		first, err := rows(source, "")
		if err != nil {
			return nil, err
		}
		if first == "" {
			continue
		}
		other, err := rows("", first)
		if err != nil {
			return nil, err
		}
		if other != "" {
			ids = append(ids, a.ID)
		}
	}
	return ids, nil
}
