package similarity

import (
	"context"
	"errors"
	"sort"
)

type photoMatchFile struct {
	ID     uint // files.id determines the scanner's comparison direction
	Item   Item
	Prints map[string]photoSignature
}

type PhotoMatchPair struct {
	Left, Right                          Item
	Evidence                             []Evidence
	Stacked, StackConflict, ExtendsStack bool
}

// Distinct logical photos sort first. Within a native photo stack, Right is
// the two physical file UIDs separated by '/', in display order.
type photoMatchPosition struct {
	Native      bool
	Left, Right string
}

type photoMatchCatalog struct {
	files          []photoMatchFile
	starts, owners []int
	byFile         map[string]int
	centers        map[string]string
	excluded       map[pair]bool
	distinct       distinctPhotos
	filter         Filter
	algorithms     []string
	index          map[string]*photoBlockIndex
	shared         *photoCatalogEntry
	worker         photoSpecialWorker
}

func newPhotoMatchCatalog(files []photoMatchFile, centers map[string]string, filter Filter) (*photoMatchCatalog, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	c := &photoMatchCatalog{files: files, centers: centers, filter: filter, byFile: make(map[string]int, len(files))}
	for id := range filter.Minimum {
		if !isPhotoAlgorithm(id) {
			return nil, errors.New("direct photo search requires photo algorithms")
		}
		c.algorithms = append(c.algorithms, id)
	}
	sort.Strings(c.algorithms)
	sort.Slice(files, func(i, j int) bool {
		if files[i].Item.UID != files[j].Item.UID {
			return files[i].Item.UID < files[j].Item.UID
		}
		return files[i].Item.FileUID < files[j].Item.FileUID
	})
	for i, f := range files {
		if i == 0 || f.Item.UID != files[i-1].Item.UID {
			c.starts = append(c.starts, i)
		}
		c.owners = append(c.owners, len(c.starts)-1)
		c.byFile[f.Item.FileUID] = i
	}
	c.starts = append(c.starts, len(files))
	return c, nil
}

func (c *photoMatchCatalog) close() { c.worker.close() }

type photoCandidate struct {
	a, b     int
	position photoMatchPosition
}

type photoBatchVote struct {
	evidence []Evidence
	special  int
}

func (c *photoMatchCatalog) inRange(id string, score float64) bool {
	return score >= c.filter.Minimum[id] && score <= c.filter.upper(id)
}

func (c *photoMatchCatalog) scannerOrder(p photoCandidate) (photoMatchFile, photoMatchFile) {
	a, b := c.files[p.a], c.files[p.b]
	if a.ID > b.ID || a.ID == b.ID && a.Item.FileUID > b.Item.FileUID {
		return b, a
	}
	return a, b
}

// Compare all selected algorithms on the same two physical files. A quorum
// cannot be assembled from unrelated file versions within the logical photos.
func (c *photoMatchCatalog) scoreBatch(ctx context.Context, candidates []photoCandidate) ([]photoBatchVote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	votes := make([]photoBatchVote, len(candidates))
	for i, p := range candidates {
		a, b := c.scannerOrder(p)
		for _, id := range c.algorithms {
			l, r := a.Prints[id], b.Prints[id]
			if len(l.data) == 0 || len(r.data) == 0 {
				continue
			}
			if photoHashWidth[id] == 0 {
				votes[i].special++
				continue
			}
			score, native, detail := scoreBinaryPhoto(id, l, r)
			if c.inRange(id, score) {
				votes[i].evidence = append(votes[i].evidence, Evidence{Algorithm: id, Score: score, Native: native, Detail: detail, LeftFile: a.Item.FileUID, RightFile: b.Item.FileUID})
			}
		}
	}
	for _, id := range c.algorithms {
		if photoHashWidth[id] != 0 {
			continue
		}
		var inputs []photoSpecialInput
		var indices []int
		for i, p := range candidates {
			vote := &votes[i]
			if len(vote.evidence)+vote.special < c.filter.Quorum {
				continue
			}
			a, b := c.scannerOrder(p)
			l, r := a.Prints[id], b.Prints[id]
			if len(l.data) == 0 || len(r.data) == 0 {
				continue
			}
			vote.special--
			inputs = append(inputs, photoSpecialInput{Left: l.data, Right: r.data})
			indices = append(indices, i)
		}
		scores, err := c.worker.score(ctx, id, inputs)
		if err != nil {
			return nil, err
		}
		for j, s := range scores {
			if !c.inRange(id, s.Score) {
				continue
			}
			i := indices[j]
			a, b := c.scannerOrder(candidates[i])
			votes[i].evidence = append(votes[i].evidence, Evidence{Algorithm: id, Score: s.Score, Native: s.Native, Detail: s.Detail, LeftFile: a.Item.FileUID, RightFile: b.Item.FileUID})
		}
	}
	return votes, nil
}

func betterPhotoWitness(votes, old []Evidence) bool {
	if len(votes) != len(old) {
		return len(votes) > len(old)
	}
	var sum, previous float64
	for _, v := range votes {
		sum += v.Score
	}
	for _, v := range old {
		previous += v.Score
	}
	return sum > previous
}

func (c *photoMatchCatalog) hit(p photoCandidate, evidence []Evidence) PhotoMatchPair {
	a, b := c.files[p.a].Item, c.files[p.b].Item
	stacked := sameStack(a, b, c.centers)
	sort.Slice(evidence, func(i, j int) bool { return evidence[i].Algorithm < evidence[j].Algorithm })
	return PhotoMatchPair{Left: a, Right: b, Evidence: evidence, Stacked: stacked,
		ExtendsStack:  !stacked && (c.centers[a.UID] != "" || c.centers[b.UID] != ""),
		StackConflict: !stacked && c.centers[a.UID] != "" && c.centers[b.UID] != ""}
}

// page returns confirmed physical witnesses in stable logical photo order.
func (c *photoMatchCatalog) page(ctx context.Context, source string, after photoMatchPosition, count int) ([]PhotoMatchPair, photoMatchPosition, bool, error) {
	if count < 1 {
		return nil, after, false, errors.New("invalid page size")
	}
	start, end := 0, len(c.starts)-1
	src := -1
	if source != "" {
		var ok bool
		if src, ok = c.byFile[source]; !ok {
			return nil, after, false, ErrPairSource
		}
		start, end = c.owners[src], c.owners[src]+1
	}
	// Building an index for a single anchor costs more than one linear pass.
	if !after.Native && c.index == nil && (src < 0 || c.shared != nil) {
		c.index = make(map[string]*photoBlockIndex)
		for _, id := range c.algorithms {
			if err := ctx.Err(); err != nil {
				return nil, after, false, err
			}
			if c.shared != nil {
				c.index[id] = c.shared.blockIndex(ctx, id, c.filter.Minimum[id], src < 0)
			} else {
				c.index[id] = newPhotoBlockIndex(ctx, c.files, c.owners, id, c.filter.Minimum[id])
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, after, false, err
	}
	ownerAt := func(uid string, strict bool) int {
		return sort.Search(len(c.starts)-1, func(i int) bool {
			candidate := c.files[c.starts[i]].Item.UID
			return candidate > uid || !strict && candidate == uid
		})
	}
	result := make([]PhotoMatchPair, 0, count)
	last := after
	var current photoMatchPosition
	var winner PhotoMatchPair
	finish := func() bool {
		if len(winner.Evidence) == 0 {
			return false
		}
		if len(result) == count {
			return true
		}
		result = append(result, winner)
		last = current
		winner = PhotoMatchPair{}
		return false
	}
	const batchSize = 256
	batch := make([]photoCandidate, 0, batchSize)
	flush := func() (bool, error) {
		if len(batch) == 0 {
			return false, nil
		}
		votes, err := c.scoreBatch(ctx, batch)
		if err != nil {
			return false, err
		}
		for i, p := range batch {
			if current != p.position {
				if finish() {
					return true, nil
				}
				current = p.position
			}
			e := votes[i].evidence
			// A further qualifying physical witness is enough to promise
			// another page; its logical pair will be ranked on that page.
			if len(e) >= c.filter.Quorum && len(result) == count {
				return true, nil
			}
			if len(e) >= c.filter.Quorum && betterPhotoWitness(e, winner.Evidence) {
				winner = c.hit(p, e)
			}
		}
		batch = batch[:0]
		return false, nil
	}
	push := func(p photoCandidate) (bool, error) {
		// Shared postings include files awaiting validation in this request.
		if len(c.files[p.a].Prints) < c.filter.Quorum || len(c.files[p.b].Prints) < c.filter.Quorum {
			return false, nil
		}
		a, b := c.files[p.a].Item, c.files[p.b].Item
		if c.excluded[findingPairKey(a, b)] || c.distinct.separates(a, b) {
			return false, nil
		}
		batch = append(batch, p)
		if len(batch) == batchSize {
			return flush()
		}
		return false, nil
	}
	if !after.Native {
		begin := start
		if src < 0 && after.Left != "" {
			begin = max(begin, ownerAt(after.Left, false))
		}
		for i := begin; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return nil, last, false, err
			}
			a, b := c.starts[i], c.starts[i+1]
			left := c.files[a].Item
			// Sparse posting lists may never fill a whole batch. Flush at
			// anchor boundaries so a short page can return promptly.
			if i%64 == 0 && len(batch) > 0 {
				if more, err := flush(); more || err != nil {
					return result, last, more, err
				}
				if finish() {
					return result, last, true, nil
				}
			}
			if c.filter.Stack == "stacked" && c.centers[left.UID] == "" {
				continue
			}
			lo := i + 1
			if src >= 0 {
				a, b, lo = src, src+1, 0
			} else {
				photoPairProgress(ctx, i, len(c.starts)-1)
			}
			if left.UID == after.Left {
				lo = max(lo, ownerAt(after.Right, true))
			}
			candidates, indexed := c.candidates(c.files[a:b])
			limit := len(c.starts) - 1
			from := lo
			if indexed {
				from, limit = sort.SearchInts(candidates, lo), len(candidates)
			}
			for k := from; k < limit; k++ {
				if k%batchSize == 0 {
					if err := ctx.Err(); err != nil {
						return nil, last, false, err
					}
					if src >= 0 {
						photoPairProgress(ctx, k, limit)
					}
				}
				j := k
				if indexed {
					j = candidates[k]
				}
				right := c.files[c.starts[j]].Item
				if i == j || !acceptStack(c.filter.Stack, sameStack(left, right, c.centers)) {
					continue
				}
				pos := photoMatchPosition{Left: left.UID, Right: right.UID}
				for f := a; f < b; f++ {
					for g := c.starts[j]; g < c.starts[j+1]; g++ {
						more, err := push(photoCandidate{f, g, pos})
						if more || err != nil {
							return result, last, more, err
						}
					}
				}
			}
		}
	}
	if c.filter.Stack != "unstacked" {
		begin := start
		if src < 0 && after.Native {
			begin = max(begin, ownerAt(after.Left, false))
		}
		for i := begin; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return nil, last, false, err
			}
			fstart, fend := c.starts[i], c.starts[i+1]
			left := c.files[fstart].Item.UID
			if after.Native && left < after.Left {
				continue
			}
			for a := fstart; a < fend; a++ {
				if src >= 0 && a != src {
					continue
				}
				lo := a + 1
				if src >= 0 {
					lo = fstart
				}
				for b := lo; b < fend; b++ {
					if b == a {
						continue
					}
					right := c.files[a].Item.FileUID + "/" + c.files[b].Item.FileUID
					if after.Native && left == after.Left && right <= after.Right {
						continue
					}
					more, err := push(photoCandidate{a, b, photoMatchPosition{Native: true, Left: left, Right: right}})
					if more || err != nil {
						return result, last, more, err
					}
				}
			}
		}
	}
	if more, err := flush(); more || err != nil {
		return result, last, more, err
	}
	more := finish()
	return result, last, more, nil
}
