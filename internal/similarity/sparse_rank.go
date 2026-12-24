package similarity

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// Physical file IDs and repeated strings occupy four bytes per reference.
// Chunking keeps growing the vote list from copying millions of previous votes.
const sparseVoteBatch = 8192

type sparseVote struct {
	a, b, algorithm, detail, left, right uint32
	score, native                        float64
}

type sparseRank struct {
	nearby map[uint64][]uint64
	ids    map[string]uint32
	items  []Item
	labels map[string]uint32
	text   []string
	votes  [][]sparseVote
	n      int
	extra  map[uint32][][2]string
}

// item interns a physical identity separately for native stack comparisons.
func (r *sparseRank) item(file Item) uint32 {
	key := groupItemKey(file)
	if id, ok := r.ids[key]; ok {
		r.items[id] = file
		return id
	}
	id := uint32(len(r.items))
	r.ids[key] = id
	r.items = append(r.items, file)
	return id
}

// label interns algorithm names, repeated details and witness identifiers.
func (r *sparseRank) label(s string) uint32 {
	if id, ok := r.labels[s]; ok {
		return id
	}
	id := uint32(len(r.text))
	r.labels[s] = id
	r.text = append(r.text, s)
	return id
}

// add records one accepted vote without changing its scanner direction.
func (r *sparseRank) add(a, b Item, e Evidence) {
	if r.ids == nil {
		r.ids = make(map[string]uint32)
		r.labels = make(map[string]uint32)
	}
	left, right := r.item(a), r.item(b)
	if left > right {
		left, right = right, left
	}
	if r.n%sparseVoteBatch == 0 {
		r.votes = append(r.votes, make([]sparseVote, sparseVoteBatch))
	}
	*r.vote(uint32(r.n)) = sparseVote{
		a: left, b: right, score: e.Score, native: e.Native, algorithm: r.label(e.Algorithm),
		detail: r.label(e.Detail), left: r.label(e.LeftFile), right: r.label(e.RightFile),
	}
	if e.Files != nil {
		if r.extra == nil {
			r.extra = make(map[uint32][][2]string)
		}
		r.extra[uint32(r.n)] = e.Files
	}
	r.n++
}

// vote resolves a compact vote reference.
func (r *sparseRank) vote(id uint32) *sparseVote {
	return &r.votes[id/sparseVoteBatch][id%sparseVoteBatch]
}

// sparseOffsets converts counts to starting positions for contiguous buckets.
func sparseOffsets(counts []int) {
	total := 0
	for i, n := range counts {
		counts[i], total = total, total+n
	}
}

// pairOrder performs two stable counting passes on dense file IDs. Equal
// pairs keep arrival order, including ties and multiple video witnesses.
func (r *sparseRank) pairOrder() []uint32 {
	first, second := make([]int, len(r.items)), make([]int, len(r.items))
	for i := range r.n {
		v := r.vote(uint32(i))
		first[v.b]++
		second[v.a]++
	}
	sparseOffsets(first)
	sparseOffsets(second)
	tmp, ordered := make([]uint32, r.n), make([]uint32, r.n)
	for i := range r.n {
		b := r.vote(uint32(i)).b
		tmp[first[b]] = uint32(i)
		first[b]++
	}
	for _, id := range tmp {
		a := r.vote(id).a
		ordered[second[a]] = id
		second[a]++
	}
	return ordered
}

type sparseScore struct {
	mean         float64
	count, width uint32
}

type sparseLink struct{ other, start uint32 }
type sparseStar struct {
	center uint32
	links  []sparseLink
	top    sparseScore
}

// score sorts only the votes of one pair. Summing each algorithm's best
// score in lexical order preserves the exact floating point mean and version.
func (r *sparseRank) score(ids []uint32, colorScore float64) sparseScore {
	if len(ids) == 1 {
		if colorScore > 0 {
			return sparseScore{(r.vote(ids[0]).score + colorScore) / 2, 2, 1}
		}
		return sparseScore{r.vote(ids[0]).score, 1, 1}
	}
	slices.SortStableFunc(ids, func(a, b uint32) int {
		return strings.Compare(r.text[r.vote(a).algorithm], r.text[r.vote(b).algorithm])
	})
	s := sparseScore{width: uint32(len(ids))}
	for i := 0; i < len(ids); {
		best := r.vote(ids[i])
		if colorScore > 0 && r.text[best.algorithm] > "colorhash" {
			s.mean += colorScore
			s.count++
			colorScore = 0
		}
		i++
		for i < len(ids) && r.vote(ids[i]).algorithm == best.algorithm {
			if v := r.vote(ids[i]); v.score > best.score {
				best = v
			}
			i++
		}
		s.mean += best.score
		s.count++
	}
	if colorScore > 0 {
		s.mean += colorScore
		s.count++
	}
	s.mean /= float64(s.count)
	return s
}

// evidence expands complete witnesses only for members of winning stars.
func (r *sparseRank) evidence(ids []uint32, count uint32) []Evidence {
	out := make([]Evidence, 0, count)
	for i := 0; i < len(ids); {
		winner := ids[i]
		best := r.vote(winner)
		algorithm := r.text[best.algorithm]
		video := algorithm == "vpdq" || strings.HasSuffix(algorithm, "-photo-in-video")
		var files [][2]string
		for i < len(ids) && r.vote(ids[i]).algorithm == best.algorithm {
			v := r.vote(ids[i])
			if video {
				files = append(files, [2]string{r.text[v.left], r.text[v.right]})
			}
			if v.score > best.score {
				winner, best = ids[i], v
			}
			i++
		}
		if !video {
			files = r.extra[winner]
		}
		out = append(out, Evidence{Algorithm: algorithm, Score: best.score, Native: best.native,
			Detail: r.text[best.detail], LeftFile: r.text[best.left], RightFile: r.text[best.right], Files: files})
	}
	return out
}

// sparseCompare orders compact edges by the same criteria as better.
func sparseCompare(a, b sparseScore, x, y *Item) int {
	if a.count != b.count {
		return cmp.Compare(b.count, a.count)
	}
	if a.mean != b.mean {
		return cmp.Compare(b.mean, a.mean)
	}
	if x.UID != y.UID {
		return strings.Compare(x.UID, y.UID)
	}
	return strings.Compare(x.FileUID, y.FileUID)
}

// neighbors allocates exactly two small links per accepted pair, omitting
// directions where the center would be an unindexed physical copy.
func (r *sparseRank) neighbors(ids []uint32, f Filter, color func(a, b uint32) float64) ([][]sparseLink, []sparseScore) {
	scores := make([]sparseScore, len(ids))
	degrees := make([]int, len(r.items))
	total := 0
	for i := 0; i < len(ids); {
		a, b := r.vote(ids[i]).a, r.vote(ids[i]).b
		start := i
		for i < len(ids) && r.vote(ids[i]).a == a && r.vote(ids[i]).b == b {
			i++
		}
		var colorScore float64
		if color != nil {
			colorScore = color(a, b)
		}
		s := r.score(ids[start:i], colorScore)
		scores[start] = s
		if int(s.count) < f.Quorum || f.Kind != "all" && f.Kind != "" && (r.items[a].Kind != f.Kind || r.items[b].Kind != f.Kind) {
			scores[start].count = 0
			continue
		}
		if !r.items[a].Copy {
			degrees[a]++
			total++
		}
		if !r.items[b].Copy {
			degrees[b]++
			total++
		}
	}
	links := make([]sparseLink, total)
	rows := make([][]sparseLink, len(r.items))
	for i, n := range degrees {
		rows[i], links = links[:0:n], links[n:]
	}
	for i := 0; i < len(ids); i += int(scores[i].width) {
		if scores[i].count == 0 {
			continue
		}
		v := r.vote(ids[i])
		if !r.items[v.a].Copy {
			rows[v.a] = append(rows[v.a], sparseLink{v.b, uint32(i)})
		}
		if !r.items[v.b].Copy {
			rows[v.b] = append(rows[v.b], sparseLink{v.a, uint32(i)})
		}
	}
	return rows, scores
}

// rank resolves overlapping stars before expanding their winning members.
func (r *sparseRank) rank(f Filter, distinct distinctPhotos) []Group {
	ids := r.pairOrder()
	rows, scores := r.neighbors(ids, f, nil)
	stars := make([]sparseStar, 0, len(rows))
	// Every version of a logical photo shares one slot. A stamp identifies
	// the row without clearing a library-sized scratch array at every center.
	type slot struct {
		row, at int
		claimed bool
	}
	slots := make([]*slot, len(r.items))
	byUID := make(map[string]*slot, len(r.items))
	for i, file := range r.items {
		if byUID[file.UID] == nil {
			byUID[file.UID] = &slot{}
		}
		slots[i] = byUID[file.UID]
	}
	compare := func(a, b sparseLink) int {
		return sparseCompare(scores[a.start], scores[b.start], &r.items[a.other], &r.items[b.other])
	}
	for center, links := range rows {
		if len(links) == 0 {
			continue
		}
		selected := links[:0]
		var top sparseScore
		for _, link := range links {
			seen := slots[link.other]
			if seen.row == center+1 {
				if compare(link, selected[seen.at]) >= 0 {
					continue
				}
				selected[seen.at] = link
			} else {
				seen.row, seen.at = center+1, len(selected)
				selected = append(selected, link)
			}
			s := scores[link.start]
			if s.count > top.count || s.count == top.count && s.mean > top.mean {
				top = s
			}
		}
		stars = append(stars, sparseStar{uint32(center), selected, top})
	}
	slices.SortFunc(stars, func(a, b sparseStar) int {
		if len(a.links) != len(b.links) {
			return cmp.Compare(len(b.links), len(a.links))
		}
		return sparseCompare(a.top, b.top, &r.items[a.center], &r.items[b.center])
	})
	out := make([]Group, 0)
	for _, star := range stars {
		if slots[star.center].claimed {
			continue
		}
		available := star.links[:0]
		for _, link := range star.links {
			if !slots[link.other].claimed {
				available = append(available, link)
			}
		}
		slices.SortFunc(available, compare)
		g := Group{Center: r.items[star.center]}
		for _, link := range available {
			item := r.items[link.other]
			if len(distinct[photoIdentity(item)]) > 0 && slices.ContainsFunc(g.Members, func(previous Member) bool {
				return distinct.separates(previous.Item, item)
			}) {
				continue
			}
			s := scores[link.start]
			es := r.evidence(ids[link.start:link.start+s.width], s.count)
			g.Members = append(g.Members, Member{item, es, s.mean})
			slots[link.other].claimed = true
		}
		if len(g.Members) == 0 {
			continue
		}
		g.PreferredUID = preferredPhoto(g)
		slots[star.center].claimed = true
		data, _ := json.Marshal(g)
		sum := sha256.Sum256(data)
		g.Version = hex.EncodeToString(sum[:])
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Group) int {
		if f.Order == "count" && len(a.Members) != len(b.Members) {
			return cmp.Compare(len(b.Members), len(a.Members))
		}
		x, y := a.Members[0], b.Members[0]
		return sparseCompare(sparseScore{mean: x.Mean, count: uint32(len(x.Evidence))}, sparseScore{mean: y.Mean, count: uint32(len(y.Evidence))}, &a.Center, &b.Center)
	})
	return out
}
