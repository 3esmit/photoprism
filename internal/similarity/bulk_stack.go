package similarity

import (
	"context"
	"errors"
	"sort"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
)

// BulkResult counts the groups actually changed and the files added.
type BulkResult struct {
	TextReview                                   int
	Groups, Added, Skipped                       int
	Eligible, Indexed, Missing, Stale, Verifying int
	Pending, Partial                             []string
}

type bulkPlan struct {
	reviewed bool
	centers  map[string]string
	distinct distinctPhotos
	claimed  map[string]bool
	groups   []Group
	skipped  int
}

// add keeps a star of direct matches. It never merges two existing stacks
// or uses a match through an intermediate member as evidence for the center.
func (p *bulkPlan) add(center Item, members []Item) {
	if center.Copy || center.LibraryUID != "" || p.claimed[center.UID] {
		p.skipped += len(members)
		return
	}
	root := p.centers[center.UID]
	selected := make([]Member, 0, len(members))
	for _, member := range members {
		if member.Copy || member.LibraryUID != "" || member.UID == center.UID || p.claimed[member.UID] {
			p.skipped++
			continue
		}
		other := p.centers[member.UID]
		if root != "" && other != "" && root != other {
			p.skipped++
			continue
		}
		nextRoot := root
		if nextRoot == "" {
			nextRoot = other
		}
		if len(p.distinct) != 0 && !p.canAdd(center, member, selected, nextRoot) {
			p.skipped++
			continue
		}
		root = nextRoot
		selected = append(selected, Member{Item: member})
	}
	if len(selected) == 0 {
		return
	}
	g := Group{Center: center, Members: selected}
	if root == "" {
		root = preferredPhoto(g)
	}
	g.PreferredUID = root
	p.claimed[center.UID] = true
	for _, m := range selected {
		p.claimed[m.UID] = true
	}
	p.groups = append(p.groups, g)
}

func (p *bulkPlan) canAdd(center, member Item, selected []Member, root string) bool {
	if p.distinct[member.UID][center.UID] {
		return false
	}
	for _, previous := range selected {
		if p.distinct[member.UID][previous.UID] {
			return false
		}
	}
	if root != "" {
		compatible := func(uid string) bool {
			for peer := range p.distinct[uid] {
				if p.centers[peer] == root {
					return false
				}
			}
			return true
		}
		if !compatible(center.UID) || !compatible(member.UID) {
			return false
		}
		for _, previous := range selected {
			if !compatible(previous.UID) {
				return false
			}
		}
	}
	return true
}

func (p *bulkPlan) save(tx *gorm.DB, session *entity.Session, result *BulkResult) error {
	if !p.reviewed {
		groups := make([]Group, 0, len(p.groups))
		for _, g := range p.groups {
			if err := tx.Statement.Context.Err(); err != nil {
				return err
			}
			items := []Item{g.Center}
			for _, m := range g.Members {
				items = append(items, m.Item)
			}
			if reviewImageText(tx.Statement.Context, items, false).needsReview() {
				result.TextReview++
				p.skipped++
				continue
			}
			groups = append(groups, g)
		}
		p.groups = groups
		p.claimed = make(map[string]bool)
		for _, g := range groups {
			p.claimed[g.Center.UID] = true
			for _, m := range g.Members {
				p.claimed[m.UID] = true
			}
		}
	}
	// Lock all selected photos in a consistent order before checking memberships.
	ids := make([]string, 0, len(p.claimed)+len(p.groups))
	seen := make(map[string]bool)
	for uid := range p.claimed {
		ids = append(ids, uid)
		seen[uid] = true
	}
	for _, g := range p.groups {
		if !seen[g.PreferredUID] {
			ids = append(ids, g.PreferredUID)
			seen[g.PreferredUID] = true
		}
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		result.Skipped = p.skipped
		return nil
	}
	current := make(map[string]string, len(ids))
	for start := 0; start < len(ids); start += 1000 {
		batch := ids[start:min(start+1000, len(ids))]
		var visible []entity.Photo
		q := search.ScopeVisibleSelection(tx.Model(&entity.Photo{}), session, batch).
			Where("photos.photo_uid IN ?", batch).Order("photos.photo_uid").Clauses(clause.Locking{Strength: "UPDATE"})
		if err := q.Find(&visible).Error; err != nil {
			return err
		}
		if len(visible) != len(batch) {
			return errors.New("a photo or stack is no longer accessible")
		}
		var locked []entity.SimilarityStackMember
		if err := tx.Where("photo_uid IN ?", batch).Order("photo_uid").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&locked).Error; err != nil {
			return err
		}
		for _, row := range locked {
			current[row.PhotoUID] = row.CenterUID
		}
	}
	for uid := range p.claimed {
		if current[uid] != p.centers[uid] {
			return errors.New("a stack changed during the search; retry")
		}
	}
	for _, g := range p.groups {
		if current[g.PreferredUID] != p.centers[g.PreferredUID] {
			return errors.New("a stack changed during the search; retry")
		}
		members := []string{g.Center.UID}
		for _, m := range g.Members {
			members = append(members, m.UID)
		}
		if err := saveStack(tx, members, g.PreferredUID); err != nil {
			return err
		}
		result.Groups++
		for _, uid := range members {
			if p.centers[uid] == "" {
				result.Added++
			}
		}
	}
	result.Skipped = p.skipped
	return nil
}

// StackAllGroups applies the current search to every result, irrespective of page.
func StackAllGroups(ctx context.Context, db *gorm.DB, session *entity.Session, filter Filter, confirmations int) (result BulkResult, err error) {
	filter = filter.exactSHA1()
	if confirmations < 1 || confirmations > len(filter.Minimum) {
		return result, errors.New("invalid confirmations")
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res, err := groups(tx, session, filter, true)
		if err != nil {
			return err
		}
		result.Pending, result.Partial = res.Pending, res.Partial
		centers, err := stackCenters(tx)
		if err != nil {
			return err
		}
		distinct, err := loadDistinctPhotos(tx)
		if err != nil {
			return err
		}
		plan := bulkPlan{centers: centers, distinct: distinct, claimed: make(map[string]bool)}
		for _, g := range res.Groups {
			if g.Stacked || g.NativeStack {
				plan.skipped++
				continue
			}
			members := make([]Item, 0, len(g.Members))
			for _, m := range g.Members {
				if len(m.Evidence) < confirmations {
					plan.skipped++
					continue
				}
				reviewOnly := false
				for _, e := range m.Evidence {
					if strings.HasSuffix(e.Algorithm, "-photo-in-video") {
						reviewOnly = true
						break
					}
				}
				if reviewOnly {
					plan.skipped++
					continue
				}
				members = append(members, m.Item)
			}
			plan.add(g.Center, members)
		}
		return plan.save(tx, session, &result)
	})
	return
}

// StackAllPairs streams the matching logical pairs without accumulating all pairs.
func StackAllPairs(ctx context.Context, conf *config.Config, session *entity.Session, query PairQuery) (result BulkResult, err error) {
	err = conf.Db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query.Count, query.Cursor = 250, ""
		query.consume = func(c *hashCatalog, source int) error {
			plan := bulkPlan{centers: c.centers, distinct: c.distinct, claimed: make(map[string]bool)}
			position := pairPosition{-1, -1}
			var anchor Item
			var members []Item
			flush := func() {
				if anchor.UID != "" {
					plan.add(anchor, members)
				}
				anchor = Item{}
				members = nil
			}
			for {
				pairs, next, more, err := c.page(ctx, query.Minimum, source, 250, position)
				if err != nil {
					return err
				}
				for _, pair := range pairs {
					if pair.Left.UID != anchor.UID {
						flush()
						anchor = pair.Left
					}
					if pair.Stacked || pair.StackConflict {
						plan.skipped++
						continue
					}
					members = append(members, pair.Right)
				}
				if !more {
					break
				}
				position = next
			}
			flush()
			return plan.save(tx, session, &result)
		}
		coverage, err := searchPairs(ctx, tx, conf, session, query)
		result.Eligible, result.Indexed, result.Missing, result.Stale, result.Verifying = coverage.Eligible, coverage.Indexed, coverage.Missing, coverage.Stale, coverage.Verifying
		if err == nil && !coverage.SourceReady {
			return errors.New("source signature is unavailable")
		}
		return err
	})
	return
}
