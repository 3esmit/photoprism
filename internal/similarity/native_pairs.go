package similarity

import (
	"context"
	"errors"
	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"gorm.io/gorm"
	"math/bits"
)

func scoreFor(distance int) float64 { return float64(64-distance) * 100 / 64 }
func (c *hashCatalog) upper() float64 {
	if c.maximum == nil {
		return 100
	}
	return *c.maximum
}
func (c *hashCatalog) hit(i, j, d int) HashPair {
	a, b := c.files[i], c.files[j]
	stacked := sameStack(a, b, c.centers)
	return HashPair{Left: a, Right: b, Distance: d, Score: scoreFor(d), Stacked: stacked, ExtendsStack: !stacked && (c.centers[a.UID] != "" || c.centers[b.UID] != ""), StackConflict: !stacked && c.centers[a.UID] != "" && c.centers[b.UID] != ""}
}

// Native file pairs are paged after pairs of distinct logical photos, by stable photo and file IDs.
func (c *hashCatalog) nativePage(ctx context.Context, out *[]HashPair, q PairQuery, source int, after, token string) (string, error) {
	last := after
	for i := 0; i < len(c.starts)-1; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if source >= 0 && i != c.owners[source] {
			continue
		}
		for a := c.starts[i]; a < c.starts[i+1]; a++ {
			if source >= 0 && a != source {
				continue
			}
			for b := c.starts[i]; b < c.starts[i+1]; b++ {
				if a == b || source < 0 && b < a {
					continue
				}
				key := c.files[a].UID + "/" + c.files[a].FileUID + "/" + c.files[b].FileUID
				if key <= after {
					continue
				}
				d := bits.OnesCount64(c.codes[a] ^ c.codes[b])
				score := scoreFor(d)
				if score <= 0 || score < q.Minimum || score > c.upper() {
					continue
				}
				if len(*out) == q.Count {
					return token + ".n." + last, nil
				}
				*out = append(*out, c.hit(a, b, d))
				last = key
			}
		}
	}
	return "", nil
}

type PairStackRequest struct {
	Filter                                      PairQuery
	Left, Right, LeftHash, RightHash, Preferred string
}

// Re-read the selected files and evidence in the write transaction before changing membership.
func StackPair(ctx context.Context, conf *config.Config, s *entity.Session, r PairStackRequest) error {
	if r.Left == "" || r.Right == "" || r.Left == r.Right || r.Filter.FileUID != "" && r.Filter.FileUID != r.Left {
		return errors.New("pair changed")
	}
	return conf.Db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := r.Filter
		q.FileUID = r.Left
		q.target = r.Right
		q.Count = 1
		q.Cursor = ""
		page, err := searchPairs(ctx, tx, conf, s, q)
		if err != nil {
			return err
		}
		if len(page.Pairs) != 1 {
			return errors.New("pair no longer matches the filters")
		}
		p := page.Pairs[0]
		if p.Stacked || p.StackConflict || p.Left.Hash != r.LeftHash || p.Right.Hash != r.RightHash {
			return errors.New("pair or stack changed")
		}
		center := r.Preferred
		if center == "" {
			center = preferredPhoto(Group{Center: p.Left, Members: []Member{{Item: p.Right}}})
		}
		if center != p.Left.UID && center != p.Right.UID {
			return errors.New("invalid preferred photo")
		}
		centers, err := stackCenters(tx)
		if err != nil {
			return err
		}
		if root := centers[p.Left.UID]; root != "" {
			center = root
		}
		if root := centers[p.Right.UID]; root != "" {
			center = root
		}
		var visible int64
		if err := search.ScopeVisibleSelection(tx.Model(&entity.Photo{}), s, []string{center}).Where("photos.photo_uid=?", center).Count(&visible).Error; err != nil {
			return err
		}
		if visible != 1 {
			return errors.New("stack unavailable")
		}
		if reviewImageText(ctx, []Item{p.Left, p.Right}, false).needsReview() {
			return errTextReview
		}
		return saveStack(tx, []string{p.Left.UID, p.Right.UID}, center)
	})
}
