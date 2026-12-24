package similarity

import (
	"context"
	"math/bits"
	"sort"
)

// Each range of file codes belongs to one visible photo. Both photos and files
// are ordered by UID, so ties and pagination do not depend on SQL query plans.
type hashCatalog struct {
	stack    string
	maximum  *float64
	centers  map[string]string
	distinct distinctPhotos
	codes    []uint64
	files    []Item
	starts   []int // sentinel at the end
	owners   []int
	blocks   [4]map[uint16][]int
}

func (c *hashCatalog) indexBlocks() {
	for k := range c.blocks {
		b := make(map[uint16][]int)
		for i, h := range c.codes {
			key := uint16(h >> (16 * k))
			b[key] = append(b[key], c.owners[i])
		}
		c.blocks[k] = b
	}
}

// With four disjoint blocks, probing r%4+1 blocks to distance r/4
// and the rest to r/4-1 guarantees that every neighbor hits a list.
func (c *hashCatalog) candidates(start, end, radius int) ([]int, bool) {
	if radius > 7 || len(c.codes) < 128 {
		return nil, false
	}
	var lists [][]int
	cost := 0
	for _, h := range c.codes[start:end] {
		for k, b := range c.blocks {
			local := radius / 4
			if k > radius%4 {
				local--
			}
			if local < 0 {
				continue
			}
			v := uint16(h >> (16 * k))
			list := b[v]
			lists = append(lists, list)
			cost += len(list) + 1
			if local == 1 {
				for bit := 0; bit < 16; bit++ {
					list = b[v^(1<<bit)]
					lists = append(lists, list)
					cost += len(list) + 1
				}
			}
			if cost >= len(c.codes)/2 {
				return nil, false
			}
		}
	}
	seen := make(map[int]bool, cost)
	for _, list := range lists {
		for _, j := range list {
			seen[j] = true
		}
	}
	ids := make([]int, 0, len(seen))
	for j := range seen {
		ids = append(ids, j)
	}
	sort.Ints(ids)
	return ids, true
}

type HashPair struct {
	Left, Right   Item
	Distance      int
	Score         float64
	Stacked       bool
	StackConflict bool
	ExtendsStack  bool
}
type pairPosition struct{ Left, Right int }

func (c *hashCatalog) bestDistance(start, end, photo int) (distance, left, right int) {
	distance = 65
	for a := start; a < end; a++ {
		for b := c.starts[photo]; b < c.starts[photo+1]; b++ {
			d := bits.OnesCount64(c.codes[a] ^ c.codes[b])
			if (c.maximum == nil || scoreFor(d) <= *c.maximum) && d < distance {
				distance, left, right = d, a, b
				if d == 0 {
					return
				}
			}
		}
	}
	return
}

func (c *hashCatalog) page(ctx context.Context, minimum float64, source, count int, after pairPosition) ([]HashPair, pairPosition, bool, error) {
	// Integer distances make this exact even for API inputs with extra decimals.
	radius := 0
	for radius < 63 && float64(63-radius)*100/64 >= minimum {
		radius++
	}
	result := make([]HashPair, 0, count)
	last := after
	begin, end := max(after.Left, 0), len(c.starts)-1
	if source >= 0 {
		begin = c.owners[source]
		end = begin + 1
	}
	for i := begin; i < end; i++ {
		if err := ctx.Err(); err != nil {
			return nil, last, false, err
		}
		a, b := c.starts[i], c.starts[i+1]
		if c.stack == "stacked" && c.centers[c.files[a].UID] == "" {
			continue
		}
		lo := i + 1
		if source >= 0 {
			a, b = source, source+1
			lo = 0
		}
		if i == after.Left {
			lo = max(lo, after.Right+1)
		}
		candidates, indexed := c.candidates(a, b, radius)
		limit := len(c.starts) - 1
		from := lo
		if indexed {
			from = sort.SearchInts(candidates, lo)
			limit = len(candidates)
		}
		for k := from; k < limit; k++ {
			if k%128 == 0 && ctx.Err() != nil {
				return nil, last, false, ctx.Err()
			}
			j := k
			if indexed {
				j = candidates[k]
			}
			if i == j || !acceptStack(c.stack, sameStack(c.files[a], c.files[c.starts[j]], c.centers)) {
				continue
			}
			distance, left, right := c.bestDistance(a, b, j)
			if distance > radius || scoreFor(distance) > c.upper() || c.distinct.separates(c.files[left], c.files[right]) {
				continue
			}
			if len(result) == count {
				return result, last, true, nil
			}
			result = append(result, c.hit(left, right, distance))
			last = pairPosition{i, j}
		}
	}
	return result, last, false, nil
}
