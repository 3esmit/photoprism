package similarity

import (
	"context"
	"encoding/binary"
	"slices"
	"sort"
)

// Disjoint 16-bit blocks give a lossless candidate set. The number of
// blocks and their probe radii depend on the requested Hamming radius.
// Wide or dense queries fall back to the contiguous fingerprints.
type photoBlock struct {
	offset int
	// Sorted (block value, logical owner) tuples. Equal postings from
	// multiple PDQ variants or physical file versions occupy one entry.
	postings []uint64
}

type photoBlockIndex struct {
	blocks         []photoBlock
	exact          map[string][]int
	pdq            *pdqIndex
	radius, stride int
}

// newPhotoBlockIndex builds a lossless candidate index for selective radii.
func newPhotoBlockIndex(ctx context.Context, files []photoMatchFile, owners []int, id string, minimum float64) *photoBlockIndex {
	w := photoHashWidth[id]
	if w == 0 || len(files) < 128 {
		return nil
	}
	stride := (w + 7) / 8
	r := photoRadius(w, minimum)
	if id == "pdq" && r < 32 {
		index := newPDQIndex(ctx, files, owners, r)
		if index == nil {
			return nil
		}
		return &photoBlockIndex{pdq: index, radius: r, stride: stride}
	}
	if r == 0 {
		idx := &photoBlockIndex{stride: stride, exact: make(map[string][]int, len(files))}
		for i, f := range files {
			if i%1024 == 0 && ctx.Err() != nil {
				return nil
			}
			data := f.Prints[id].data
			for start := 0; start < len(data); start += stride {
				key := string(data[start : start+stride])
				hits := idx.exact[key]
				if len(hits) == 0 || hits[len(hits)-1] != owners[i] {
					idx.exact[key] = append(hits, owners[i])
				}
			}
		}
		return idx
	}
	k := min(16, stride/2, r+1)
	if r >= 2*k {
		return nil
	}
	idx := &photoBlockIndex{radius: r, stride: stride, blocks: make([]photoBlock, k)}
	for n := range idx.blocks {
		block := &idx.blocks[n]
		block.offset = (stride / 2 * (2*n + 1) / (2 * k)) * 2
		for f, file := range files {
			if f%1024 == 0 && ctx.Err() != nil {
				return nil
			}
			data := file.Prints[id].data
			for start := 0; start < len(data); start += stride {
				v := binary.BigEndian.Uint16(data[start+block.offset:])
				block.postings = append(block.postings, uint64(v)<<32|uint64(owners[f]))
			}
		}
		slices.Sort(block.postings)
		// The most common case is one posting per photo. Compact in place.
		block.postings = slices.Compact(block.postings)
	}
	return idx
}

func (b *photoBlock) lookup(v uint16) []uint64 {
	lo := uint64(v) << 32
	hi := lo + (1 << 32)
	n := len(b.postings)
	i := sort.Search(n, func(i int) bool { return b.postings[i] >= lo })
	j := sort.Search(n-i, func(j int) bool { return b.postings[i+j] >= hi })
	return b.postings[i : i+j]
}

// candidates returns possible logical owners, or false for a dense linear pass.
func (idx *photoBlockIndex) candidates(files []photoMatchFile, id string, budget int) (map[int]struct{}, bool) {
	if idx.pdq != nil {
		return idx.pdq.candidates(files, idx.radius, max(4096, 4*budget))
	}
	found := make(map[int]struct{})
	if idx.exact != nil {
		for _, f := range files {
			data := f.Prints[id].data
			for start := 0; start < len(data); start += idx.stride {
				hits := idx.exact[string(data[start:start+idx.stride])]
				budget -= len(hits)
				if budget < 0 {
					return nil, false
				}
				for _, i := range hits {
					found[i] = struct{}{}
				}
			}
		}
		return found, true
	}
	probe := func(b *photoBlock, v uint16) bool {
		list := b.lookup(v)
		budget -= len(list) + 1
		if budget < 0 {
			return false
		}
		for _, p := range list {
			found[int(uint32(p))] = struct{}{}
		}
		return true
	}
	for _, file := range files {
		data := file.Prints[id].data
		for start := 0; start < len(data); start += idx.stride {
			for i, b := range idx.blocks {
				// A miss in every block costs at least radius+1 bit
				// differences, by construction (pigeonhole principle).
				local := idx.radius / len(idx.blocks)
				if i > idx.radius%len(idx.blocks) {
					local--
				}
				if local < 0 {
					continue
				}
				v := binary.BigEndian.Uint16(data[start+b.offset:])
				if !probe(&b, v) {
					return nil, false
				}
				if local > 0 {
					for bit := 0; bit < 16; bit++ {
						if !probe(&b, v^(1<<bit)) {
							return nil, false
						}
					}
				}
			}
		}
	}
	return found, true
}

// An unindexed algorithm may vote on any pair. For q confirmations there
// must still be at least q-unindexed confirmations in the indexed lists.
func (c *photoMatchCatalog) candidates(files []photoMatchFile) ([]int, bool) {
	unbounded := 0
	var lists []map[int]struct{}
	for _, id := range c.algorithms {
		available := false
		for _, f := range files {
			if len(f.Prints[id].data) > 0 {
				available = true
				break
			}
		}
		if !available {
			continue
		}
		idx := c.index[id]
		if idx == nil {
			unbounded++
			continue
		}
		list, bounded := idx.candidates(files, id, len(c.files)/2)
		if !bounded {
			unbounded++
			continue
		}
		lists = append(lists, list)
	}
	needed := c.filter.Quorum - unbounded
	if needed <= 0 {
		return nil, false
	}
	if needed > len(lists) {
		return nil, true
	}
	counts := map[int]int{}
	for _, list := range lists {
		for i := range list {
			counts[i]++
		}
	}
	out := make([]int, 0, len(counts))
	for i, n := range counts {
		if n >= needed {
			out = append(out, i)
		}
	}
	sort.Ints(out)
	return out, true
}
