package similarity

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
)

// Filter selects applicable algorithms and their individual minimum scores.
type Filter struct {
	Minimum       map[string]float64
	Quorum        int
	Kind, Order   string
	Offset, Count int
}

// Validate checks the scope and pagination of a similarity request.
func (f Filter) Validate() error {
	if len(f.Minimum) == 0 || f.Quorum < 1 || f.Quorum > len(f.Minimum) {
		return errors.New("select algorithms and a valid quorum")
	}
	for id, v := range f.Minimum {
		if _, ok := Find(id); !ok || math.IsNaN(v) || v < 0 || v > 100 {
			return errors.New("invalid algorithm or minimum")
		}
	}
	if f.Kind != "" && f.Kind != "all" && f.Kind != "photo" && f.Kind != "audio" && f.Kind != "video" {
		return errors.New("invalid media type")
	}
	if f.Order != "" && f.Order != "match" && f.Order != "count" {
		return errors.New("invalid order")
	}
	if f.Offset < 0 || f.Count < 0 || f.Count > 1000 {
		return errors.New("invalid pagination")
	}
	return nil
}

// Item identifies an accessible medium or an exact physical copy.
type Item struct {
	UID, FileUID, Name, Kind, Hash string
	Size                           int64
	Width, Height                  int
	Copy                           bool
}

// Evidence explains one vote for a pair of media items.
type Evidence struct {
	Algorithm     string
	Score, Native float64
	Detail        string
}

// Member holds one independently matched item and the algorithms confirming it.
type Member struct {
	Item
	Evidence []Evidence
	Mean     float64
}

// Group is a star of direct matches, with a version used to preview stacking.
type Group struct {
	Center       Item
	Members      []Member
	Version      string
	PreferredUID string
	StackUID     string
	Stacked      bool
}

// Result pages ranked groups and reports the scans needing a wider search.
type Result struct {
	Groups  []Group
	Total   int
	Pending []string
	Partial []string
}
type pair struct{ left, right string }

// Groups ranks direct evidence after applying visibility and current content hashes.
func Groups(db *gorm.DB, session *entity.Session, filter Filter) (Result, error) {
	result := Result{Groups: []Group{}, Pending: []string{}}
	if err := filter.Validate(); err != nil {
		return result, err
	}
	var rows []struct {
		FileUID, PhotoUID, FileName, FileHash, PhotoType string
		FileSize                                         int64
		FileWidth, FileHeight                            int
	}
	q := sourceQuery(db)
	if session != nil {
		q = search.ScopeVisiblePhotos(q, session)
	}
	if err := q.Select("files.file_uid,files.photo_uid,files.file_name,files.file_hash,photos.photo_type,files.file_size,files.file_width,files.file_height").Order("CASE WHEN files.media_type = photos.photo_type THEN 0 ELSE 1 END,files.file_primary DESC,files.id").Scan(&rows).Error; err != nil {
		return result, err
	}
	items := map[string]Item{}
	byFile := map[string]Item{}
	byHash := map[string]Item{}
	for _, r := range rows {
		i := Item{UID: r.PhotoUID, FileUID: r.FileUID, Name: r.FileName, Kind: kindOf(r.PhotoType), Hash: r.FileHash, Size: r.FileSize, Width: r.FileWidth, Height: r.FileHeight}
		byFile[i.FileUID] = i
		if _, ok := byHash[i.Hash]; !ok {
			byHash[i.Hash] = i
		}
		if _, ok := items[i.UID]; !ok {
			items[i.UID] = i
		}
	}
	votes := map[pair]map[string]Evidence{}
	add := func(a, b Item, e Evidence) {
		if a.UID == b.UID {
			return
		}
		p := pair{a.UID, b.UID}
		if p.left > p.right {
			p.left, p.right = p.right, p.left
		}
		if votes[p] == nil {
			votes[p] = map[string]Evidence{}
		}
		if old, ok := votes[p][e.Algorithm]; !ok || e.Score > old.Score {
			votes[p][e.Algorithm] = e
		}
	}
	if _, ok := filter.Minimum["sha1"]; ok {
		for _, r := range rows {
			if r.FileHash != "" {
				add(byHash[r.FileHash], byFile[r.FileUID], Evidence{"sha1", 100, 0, "identical bytes"})
			}
		}
	}
	if _, ok := filter.Minimum["sha1"]; ok && search.PhotoSessionSeesEverything(session) {
		var copies []entity.Duplicate
		if err := db.Where("file_root = ?", entity.RootOriginals).Find(&copies).Error; err != nil {
			return result, err
		}
		for _, d := range copies {
			if owner, ok := byHash[d.FileHash]; ok && owner.Name != d.FileName {
				copy := Item{UID: fmt.Sprintf("copy-%x", sha256.Sum256([]byte(d.FileRoot+"/"+d.FileName))), Name: d.FileName, Kind: owner.Kind, Hash: d.FileHash, Size: owner.Size, Width: owner.Width, Height: owner.Height, Copy: true}
				items[copy.UID] = copy
				add(owner, copy, Evidence{"sha1", 100, 0, "identical bytes"})
			}
		}
	}
	for id, min := range filter.Minimum {
		if id == "sha1" {
			continue
		}
		var scan entity.SimilarityScan
		if err := db.Where("algorithm = ?", id).Limit(1).Find(&scan).Error; err != nil {
			return result, err
		}
		if scan.Generation == "" || min < scan.Minimum {
			result.Pending = append(result.Pending, id)
		}
		if scan.Generation != "" && scan.Manifest == "" {
			result.Partial = append(result.Partial, id)
		}
		if scan.Generation == "" {
			continue
		}
		algorithm, _ := Find(id)
		var matches []entity.SimilarityMatch
		if err := db.Where("generation = ? AND score >= ?", scan.Generation, min).Find(&matches).Error; err != nil {
			return result, err
		}
		for _, m := range matches {
			a, ok := byFile[m.LeftUID]
			b, bok := byFile[m.RightUID]
			if ok && bok && a.Hash == m.LeftHash && b.Hash == m.RightHash && algorithm.accepts(a.Kind, b.Kind) {
				add(a, b, Evidence{id, m.Score, m.Native, m.Detail})
			}
		}
	}
	sort.Strings(result.Pending)
	sort.Strings(result.Partial)
	grouped := rank(items, votes, filter)
	var stacked []entity.SimilarityStackMember
	if err := db.Find(&stacked).Error; err != nil {
		return result, err
	}
	center := map[string]string{}
	for _, s := range stacked {
		center[s.PhotoUID] = s.CenterUID
	}
	for i := range grouped {
		g := &grouped[i]
		root := center[g.Center.UID]
		g.Stacked = root != "" && center[root] == root
		for _, m := range g.Members {
			if !m.Copy && center[m.UID] != root {
				g.Stacked = false
			}
		}
		if g.Stacked {
			g.StackUID = root
			g.PreferredUID = root
		}
	}
	result.Total = len(grouped)
	count := filter.Count
	if count == 0 {
		count = 100
	}
	start := min(filter.Offset, len(grouped))
	result.Groups = grouped[start : start+min(count, len(grouped)-start)]
	return result, nil
}

// preferredPhoto uses resolution first and then file size to choose the default photo.
func preferredPhoto(g Group) string {
	best := g.Center
	for _, member := range g.Members {
		if member.Copy || member.Kind != "photo" || best.Kind != "photo" {
			continue
		}
		pixels := int64(member.Width) * int64(member.Height)
		bestPixels := int64(best.Width) * int64(best.Height)
		if pixels > bestPixels || pixels == bestPixels && member.Size > best.Size {
			best = member.Item
		}
	}
	return best.UID
}

// better orders pairs by independent votes, mean score and stable identifier.
func better(a, b Member) bool {
	if len(a.Evidence) != len(b.Evidence) {
		return len(a.Evidence) > len(b.Evidence)
	}
	if a.Mean != b.Mean {
		return a.Mean > b.Mean
	}
	return a.UID < b.UID
}

// rank resolves overlapping stars deterministically before applying the display sort.
func rank(items map[string]Item, votes map[pair]map[string]Evidence, f Filter) []Group {
	neighbors := map[string][]Member{}
	for p, m := range votes {
		if len(m) < f.Quorum {
			continue
		}
		es := make([]Evidence, 0, len(m))
		mean := 0.0
		for _, e := range m {
			es = append(es, e)
		}
		sort.Slice(es, func(i, j int) bool { return es[i].Algorithm < es[j].Algorithm })
		for _, e := range es {
			mean += e.Score
		}
		mean /= float64(len(es))
		for _, ids := range [][2]string{{p.left, p.right}, {p.right, p.left}} {
			i := items[ids[0]]
			if i.Copy || f.Kind != "all" && f.Kind != "" && (i.Kind != f.Kind || items[ids[1]].Kind != f.Kind) {
				continue
			}
			neighbors[i.UID] = append(neighbors[i.UID], Member{items[ids[1]], es, mean})
		}
	}
	groups := make([]Group, 0, len(neighbors))
	for uid, m := range neighbors {
		sort.Slice(m, func(i, j int) bool { return better(m[i], m[j]) })
		groups = append(groups, Group{Center: items[uid], Members: m})
	}
	order := func(a, b Group, count bool) bool {
		if count && len(a.Members) != len(b.Members) {
			return len(a.Members) > len(b.Members)
		}
		x, y := a.Members[0], b.Members[0]
		x.UID = a.Center.UID
		y.UID = b.Center.UID
		return better(x, y)
	}
	sort.Slice(groups, func(i, j int) bool { return order(groups[i], groups[j], true) })
	claimed := map[string]bool{}
	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		if claimed[g.Center.UID] {
			continue
		}
		kept := g.Members[:0]
		for _, m := range g.Members {
			if !claimed[m.UID] {
				kept = append(kept, m)
			}
		}
		if len(kept) == 0 {
			continue
		}
		g.Members = kept
		g.PreferredUID = preferredPhoto(g)
		claimed[g.Center.UID] = true
		for _, m := range kept {
			claimed[m.UID] = true
		}
		data, _ := json.Marshal(g)
		g.Version = fmt.Sprintf("%x", sha256.Sum256(data))
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return order(out[i], out[j], f.Order == "count") })
	return out
}

// Saved lists persisted stacks whose center and at least one member are visible.
func Saved(db *gorm.DB, session *entity.Session) ([]Group, error) {
	var rows []struct {
		CenterUID, UID, FileUID, Name, Kind, Hash string
		FileSize                                  int64
		FileWidth, FileHeight                     int
	}
	q := search.ScopeVisiblePhotos(sourceQuery(db), session).
		Joins("JOIN similarity_stack_members AS stack ON stack.photo_uid = photos.photo_uid").
		Select("stack.center_uid, photos.photo_uid AS uid, files.file_uid, files.file_name AS name, photos.photo_type AS kind, files.file_hash AS hash, files.file_size, files.file_width, files.file_height").
		Order("stack.center_uid, photos.photo_uid, CASE WHEN files.media_type = photos.photo_type THEN 0 ELSE 1 END, files.file_primary DESC, files.id")
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	groups := []Group{}
	center, last := "", ""
	var g Group
	for _, row := range rows {
		if center != row.CenterUID {
			if g.Center.UID != "" && len(g.Members) > 0 {
				groups = append(groups, g)
			}
			g = Group{Stacked: true, PreferredUID: row.CenterUID, StackUID: row.CenterUID}
			center = row.CenterUID
			last = ""
		}
		if last == row.UID {
			continue
		}
		last = row.UID
		item := Item{UID: row.UID, FileUID: row.FileUID, Name: row.Name, Kind: kindOf(row.Kind), Hash: row.Hash, Size: row.FileSize, Width: row.FileWidth, Height: row.FileHeight}
		if row.UID == center {
			g.Center = item
		} else {
			g.Members = append(g.Members, Member{Item: item})
		}
	}
	if g.Center.UID != "" && len(g.Members) > 0 {
		groups = append(groups, g)
	}
	return groups, nil
}

// Apply verifies the preview inside the transaction and records each original membership.
func Apply(db *gorm.DB, s *entity.Session, f Filter, versions []string, preferred ...map[string]string) error {
	if len(versions) == 0 || len(versions) > 1000 {
		return errors.New("invalid preview")
	}
	wanted := map[string]bool{}
	for _, v := range versions {
		wanted[v] = true
	}
	return db.Transaction(func(tx *gorm.DB) error {
		res, err := Groups(tx, s, f)
		if err != nil {
			return err
		}
		if len(res.Pending) > 0 || len(res.Partial) > 0 {
			return errors.New("scan is incomplete")
		}
		for _, g := range res.Groups {
			if !wanted[g.Version] {
				continue
			}
			delete(wanted, g.Version)
			members := []string{g.Center.UID}
			for _, m := range g.Members {
				if !m.Copy {
					for _, e := range m.Evidence {
						if strings.HasSuffix(e.Algorithm, "-photo-in-video") {
							return errors.New("photo-in-video results are for review only")
						}
					}
					members = append(members, m.UID)
				}
			}
			if len(members) < 2 {
				continue
			}
			center := g.PreferredUID
			if len(preferred) > 0 && preferred[0][g.Version] != "" {
				center = preferred[0][g.Version]
			}
			if !slices.Contains(members, center) {
				return errors.New("the selected default does not belong to the preview")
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
		}
		if len(wanted) > 0 {
			return errors.New("the preview has changed")
		}
		return nil
	})
}

// Undo removes the grouping after checking visibility of every member.
func Undo(db *gorm.DB, s *entity.Session, uid string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var members []entity.SimilarityStackMember
		if e := tx.Where("center_uid = ?", uid).Find(&members).Error; e != nil {
			return e
		}
		ids := make([]string, len(members))
		for i, m := range members {
			ids[i] = m.PhotoUID
		}
		var n int64
		q := tx.Model(&entity.Photo{}).Where("photos.photo_uid IN ?", ids)
		if err := search.ScopeVisibleSelection(q, s, ids).Count(&n).Error; err != nil {
			return err
		}
		if n != int64(len(ids)) || n == 0 {
			return errors.New("stack unavailable")
		}
		return tx.Where("center_uid = ?", uid).Delete(&entity.SimilarityStackMember{}).Error
	})
}
