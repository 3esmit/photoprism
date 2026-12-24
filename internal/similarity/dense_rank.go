package similarity

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/bits"
	"slices"
	"sort"
)

// colorItem is an authorized, published signature in the scanner's file order.
type colorItem struct {
	Item
	Code uint64
}

const colorWidth = 42

type colorBand struct {
	score [colorWidth + 1]float64
	masks []uint64
}

func newColorBand(f Filter) (band colorBand) {
	minimum, maximum := f.Minimum["colorhash"], f.upper("colorhash")
	for distance := 0; distance < colorWidth; distance++ {
		score := 100 * (1 - float64(distance)/colorWidth)
		if score < minimum || score > maximum {
			continue
		}
		band.score[distance] = score
		// Enumerating nearby codes costs at most 904 probes per class at
		// the default threshold. Broader bands visit existing codes only.
		switch distance {
		case 0:
			band.masks = append(band.masks, 0)
		case 1:
			for i := range colorWidth {
				band.masks = append(band.masks, 1<<i)
			}
		case 2:
			for i := range colorWidth {
				for j := range i {
					band.masks = append(band.masks, 1<<i|1<<j)
				}
			}
		default:
			band.masks = nil
		}
	}
	return band
}

func colorVote(colors []colorItem, i, j, distance int, score float64) Evidence {
	if i > j {
		i, j = j, i
	}
	return Evidence{Algorithm: "colorhash", Score: score, Native: float64(distance), Detail: "0 / 0",
		LeftFile: colors[i].FileUID, RightFile: colors[j].FileUID}
}

// denseDomain separates native stacks (file-to-file) from photo-to-photo
// matches. A stacked-only search also gets one domain per saved stack.
type denseDomain struct {
	codes   []uint64
	classes map[uint64]*denseClass
	photos  map[string]*densePhoto
}

type denseClass struct {
	domain *denseDomain
	code   uint64
	files  []*denseCenter
}

type densePhoto struct {
	files []*denseCenter
	// Scratch space for the best distance to the class being counted.
	from     *denseClass
	distance int
	stack    string
}

type denseCenter struct {
	item     Item
	class    *denseClass
	photo    *densePhoto
	position int
	sparse   []sparseLink
	count    int
	topVotes int
	topMean  float64
}

type denseRank struct {
	colors   []colorItem
	band     colorBand
	filter   Filter
	distinct distinctPhotos
	excluded map[pair]bool
	ignored  map[string][]string
	nodes    map[string]*denseCenter
	domains  map[string]*denseDomain
	graph    *sparseRank
	ids      []uint32
	scores   []sparseScore
	position []int
	photos   []*densePhoto
}

func (r *denseRank) center(key string, item Item) *denseCenter {
	if c := r.nodes[key]; c != nil {
		return c
	}
	c := &denseCenter{item: item}
	r.nodes[key] = c
	return c
}

func (r *denseRank) addColor(scope, key, stack string, item Item, pos int) {
	domain := r.domains[scope]
	if domain == nil {
		domain = &denseDomain{classes: make(map[uint64]*denseClass), photos: make(map[string]*densePhoto)}
		r.domains[scope] = domain
	}
	code := r.colors[pos].Code
	class := domain.classes[code]
	if class == nil {
		class = &denseClass{code: code, domain: domain}
		domain.classes[code] = class
		domain.codes = append(domain.codes, code)
	}
	p := domain.photos[item.UID]
	if p == nil {
		p = &densePhoto{stack: stack}
		domain.photos[item.UID] = p
	}
	c := r.center(key, item)
	c.position, c.class, c.photo = pos, class, p
	class.files = append(class.files, c)
	p.files = append(p.files, c)
}

func (r *denseRank) index(centers map[string]string) {
	versions := make(map[string]int, len(r.colors))
	for _, c := range r.colors {
		versions[c.UID]++
	}
	for i, c := range r.colors {
		root := centers[c.UID]
		if r.filter.Stack != "stacked" {
			r.addColor("", c.FileUID, root, c.Item, i)
		} else if root != "" {
			r.addColor("stack/"+root, c.FileUID, root, c.Item, i)
		}
		if r.filter.Stack != "unstacked" && versions[c.UID] > 1 {
			native := c.Item
			native.LibraryUID, native.UID = c.UID, c.FileUID
			r.addColor("native/"+c.UID, "native/"+c.FileUID, "", native, i)
		}
	}
	for p, ignored := range r.excluded {
		if ignored {
			r.ignored[p.left] = append(r.ignored[p.left], p.right)
			r.ignored[p.right] = append(r.ignored[p.right], p.left)
		}
	}
}

func (r *denseRank) visit(class *denseClass, fn func(*denseClass, int)) {
	domain := class.domain
	if r.graph.nearby != nil && len(r.band.masks) > 0 && len(domain.codes) > 64 {
		for _, code := range r.graph.nearby[class.code] {
			d := bits.OnesCount64(code ^ class.code)
			if other := domain.classes[code]; other != nil && r.band.score[d] > 0 {
				fn(other, d)
			}
		}
		return
	}
	if len(r.band.masks) > 0 && len(domain.codes) > len(r.band.masks)*6 {
		for _, mask := range r.band.masks {
			if other := domain.classes[class.code^mask]; other != nil {
				fn(other, bits.OnesCount64(mask))
			}
		}
		return
	}
	for _, code := range domain.codes {
		distance := bits.OnesCount64(class.code ^ code)
		if r.band.score[distance] > 0 {
			fn(domain.classes[code], distance)
		}
	}
}

// colorScore supplies one virtual vote for the same physical files. A zero
// score is never emitted by the scanner, even with a minimum of zero.
func (r *denseRank) colorScore(a, b uint32) float64 {
	i, j := r.position[a], r.position[b]
	if i < 0 || j < 0 || i == j {
		return 0
	}
	return r.band.score[bits.OnesCount64(r.colors[i].Code^r.colors[j].Code)]
}

// sparseVotes keeps compact links to the other algorithms' votes. For quorum
// greater than one, those links are the entire candidate set.
func (r *denseRank) sparseVotes(ctx context.Context) error {
	graph := r.graph
	if graph.n == 0 {
		return nil
	}
	// Different file versions can point to one photo. Reuse its slot across
	// rows so selecting the best link takes a single pass without a row sort.
	type slot struct {
		row, at int
		photo   *densePhoto
	}
	byPhoto := make(map[string]*slot, len(graph.items))
	slots := make([]*slot, len(graph.items))
	positions := make(map[string]int, len(r.colors))
	for i, c := range r.colors {
		positions[c.FileUID] = i + 1
	}
	r.position = make([]int, len(graph.items))
	for i, item := range graph.items {
		r.position[i] = positions[item.FileUID] - 1
		if byPhoto[item.UID] == nil {
			byPhoto[item.UID] = &slot{}
		}
		slots[i] = byPhoto[item.UID]
	}
	if len(r.domains) != 0 {
		// All versions of a regular photo are in the same domain. Native
		// stacks use file UIDs, disjoint from the regular photo UIDs.
		for _, domain := range r.domains {
			for uid, photo := range domain.photos {
				if entry := byPhoto[uid]; entry != nil {
					entry.photo = photo
				}
			}
		}
		r.photos = make([]*densePhoto, len(slots))
		for i, entry := range slots {
			r.photos[i] = entry.photo
		}
	}
	r.ids = graph.pairOrder()
	if err := ctx.Err(); err != nil {
		return err
	}
	rows, scores := graph.neighbors(r.ids, r.filter, r.colorScore)
	r.scores = scores
	for row, links := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(links) == 0 {
			continue
		}
		item := graph.items[row]
		c := r.center(groupItemKey(item), item)
		c.sparse = links[:0]
		for _, link := range links {
			s := scores[link.start]
			seen := slots[link.other]
			if seen.row == row+1 {
				old := c.sparse[seen.at]
				if sparseCompare(s, scores[old.start], &graph.items[link.other], &graph.items[old.other]) >= 0 {
					continue
				}
				c.sparse[seen.at] = link
			} else {
				seen.row, seen.at = row+1, len(c.sparse)
				c.sparse = append(c.sparse, link)
			}
			if int(s.count) > c.topVotes || int(s.count) == c.topVotes && s.mean > c.topMean {
				c.topVotes, c.topMean = int(s.count), s.mean
			}
		}
		c.count = len(c.sparse)
	}
	return nil
}

func (r *denseRank) sparseMember(link sparseLink) Member {
	s := r.scores[link.start]
	ids := r.ids[link.start : link.start+s.width]
	es := r.graph.evidence(ids, s.count)
	if len(es) < int(s.count) {
		v := r.graph.vote(ids[0])
		i, j := r.position[v.a], r.position[v.b]
		d := bits.OnesCount64(r.colors[i].Code ^ r.colors[j].Code)
		es = append(es, colorVote(r.colors, i, j, d, r.band.score[d]))
		sort.Slice(es, func(i, j int) bool { return es[i].Algorithm < es[j].Algorithm })
	}
	return Member{r.graph.items[link.other], es, s.mean}
}

type colorCounts [colorWidth + 1]int

// baseDistance is shared by all files in the center's class before decisions.
func (r *denseRank) baseDistance(c *denseCenter, uid string) int {
	p := c.class.domain.photos[uid]
	if p == nil || p.from != c.class || p == c.photo ||
		r.filter.Stack == "unstacked" && c.photo.stack != "" && c.photo.stack == p.stack {
		return -1
	}
	return p.distance
}

func (r *denseRank) distance(c *denseCenter, uid string) int {
	d := r.baseDistance(c, uid)
	if d < 0 {
		return -1
	}
	target := c.class.domain.photos[uid]
	if r.excluded[findingPairKey(c.item, target.files[0].item)] {
		return -1
	}
	if !r.distinct[photoIdentity(c.item)][photoIdentity(target.files[0].item)] {
		return d
	}
	// A distinct-photo decision does not exclude a version with identical bytes.
	best := -1
	for _, v := range target.files {
		d = bits.OnesCount64(c.class.code ^ v.class.code)
		if r.band.score[d] > 0 && !r.distinct.separates(c.item, v.item) && (best < 0 || d < best) {
			best = d
		}
	}
	return best
}

// countClass counts each neighboring photo once per code, including its best
// file version. Per-center work is proportional to actual exceptions and other
// algorithms' votes, independent of the number of same-color file pairs.
func (r *denseRank) countClass(class *denseClass) {
	var total colorCounts
	byStack := make(map[string]*colorCounts)
	r.visit(class, func(other *denseClass, d int) {
		for _, file := range other.files {
			p := file.photo
			if p.from == class && p.distance <= d {
				continue
			}
			var stack *colorCounts
			if r.filter.Stack == "unstacked" && p.stack != "" {
				stack = byStack[p.stack]
				if stack == nil {
					stack = &colorCounts{}
					byStack[p.stack] = stack
				}
			}
			if p.from == class {
				total[p.distance]--
				if stack != nil {
					stack[p.distance]--
				}
			}
			p.from, p.distance = class, d
			total[d]++
			if stack != nil {
				stack[d]++
			}
		}
	})
	for _, c := range class.files {
		count := total
		if stack := byStack[c.photo.stack]; stack != nil {
			for i, n := range stack {
				count[i] -= n
			}
		} else if c.photo.from == class {
			count[c.photo.distance]--
		}
		for _, uid := range r.ignored[c.item.UID] {
			if d := r.baseDistance(c, uid); d >= 0 {
				count[d]--
			}
		}
		for uid := range r.distinct[photoIdentity(c.item)] {
			d := r.baseDistance(c, uid)
			if d < 0 || r.excluded[findingPairKey(c.item, class.domain.photos[uid].files[0].item)] {
				continue
			}
			count[d]--
			if allowed := r.distance(c, uid); allowed >= 0 {
				count[allowed]++
			}
		}
		// The sparse link already passed the stack and ignore filters. A
		// distinct-photo decision can still disqualify a different version.
		separate := r.distinct[photoIdentity(c.item)]
		for _, link := range c.sparse {
			if p := r.photos[link.other]; p == nil || p.from != class {
				continue
			}
			if len(separate) == 0 || r.distance(c, r.graph.items[link.other].UID) >= 0 {
				c.count--
			}
		}
		for d, n := range count {
			if n > 0 {
				c.count += n
				if c.topVotes == 0 || c.topVotes == 1 && r.band.score[d] > c.topMean {
					c.topVotes, c.topMean = 1, r.band.score[d]
				}
			}
		}
	}
}

// members expands only a surviving center. Claimed photos are retired from
// each class on first encounter so later centers skip them in constant time.
func (r *denseRank) members(c *denseCenter, claimed map[string]bool) []Member {
	best := make(map[string]Member)
	for _, link := range c.sparse {
		uid := r.graph.items[link.other].UID
		if !claimed[uid] {
			best[uid] = r.sparseMember(link)
		}
	}
	if c.class != nil {
		r.visit(c.class, func(other *denseClass, distance int) {
			available := other.files[:0]
			for _, target := range other.files {
				b := target.item
				if claimed[b.UID] {
					continue
				}
				available = append(available, target)
				if target.photo == c.photo || r.filter.Stack == "unstacked" && c.photo.stack != "" && c.photo.stack == target.photo.stack ||
					r.excluded[findingPairKey(c.item, b)] || r.distinct.separates(c.item, b) {
					continue
				}
				score := r.band.score[distance]
				e := colorVote(r.colors, c.position, target.position, distance, score)
				m := Member{b, []Evidence{e}, score}
				if previous, ok := best[b.UID]; !ok || better(m, previous) {
					best[b.UID] = m
				}
			}
			other.files = available
		})
	}
	members := make([]Member, 0, len(best))
	for _, m := range best {
		members = append(members, m)
	}
	sort.Slice(members, func(i, j int) bool { return better(members[i], members[j]) })
	kept := members[:0]
	for _, m := range members {
		if len(r.distinct[photoIdentity(m.Item)]) == 0 || !slices.ContainsFunc(kept, func(previous Member) bool {
			return r.distinct.separates(previous.Item, m.Item)
		}) {
			kept = append(kept, m)
		}
	}
	return kept
}

// rankWithColor is equivalent to rank with the complete set of colorhash
// edges. It ranks stars using their original sizes before resolving overlaps.
func (graph *sparseRank) rankWithColor(ctx context.Context, f Filter, distinct distinctPhotos, colors []colorItem, centers map[string]string, excluded map[pair]bool) ([]Group, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := denseRank{graph: graph, colors: colors, band: newColorBand(f), filter: f, distinct: distinct, excluded: excluded,
		nodes: make(map[string]*denseCenter, max(len(colors), len(graph.items))), domains: make(map[string]*denseDomain), ignored: make(map[string][]string)}
	if f.Quorum == 1 && r.band.score != [colorWidth + 1]float64{} && (f.Kind == "" || f.Kind == "all" || f.Kind == "photo") {
		r.index(centers)
	}
	if err := r.sparseVotes(ctx); err != nil {
		return nil, err
	}
	for _, domain := range r.domains {
		for _, class := range domain.classes {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			r.countClass(class)
		}
	}
	candidates := make([]*denseCenter, 0, len(r.nodes))
	for _, c := range r.nodes {
		if c.count > 0 {
			candidates = append(candidates, c)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.count != b.count {
			return a.count > b.count
		}
		if a.topVotes != b.topVotes {
			return a.topVotes > b.topVotes
		}
		if a.topMean != b.topMean {
			return a.topMean > b.topMean
		}
		if a.item.UID == b.item.UID {
			return a.item.FileUID < b.item.FileUID
		}
		return a.item.UID < b.item.UID
	})
	claimed := make(map[string]bool)
	out := make([]Group, 0)
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if claimed[c.item.UID] {
			continue
		}
		g := Group{Center: c.item, Members: r.members(c, claimed)}
		if len(g.Members) == 0 {
			continue
		}
		g.PreferredUID = preferredPhoto(g)
		claimed[c.item.UID] = true
		for _, m := range g.Members {
			claimed[m.UID] = true
		}
		data, _ := json.Marshal(g)
		g.Version = fmt.Sprintf("%x", sha256.Sum256(data))
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if f.Order == "count" && len(a.Members) != len(b.Members) {
			return len(a.Members) > len(b.Members)
		}
		x, y := a.Members[0], b.Members[0]
		x.UID, x.FileUID = a.Center.UID, a.Center.FileUID
		y.UID, y.FileUID = b.Center.UID, b.Center.FileUID
		return better(x, y)
	})
	return out, nil
}
