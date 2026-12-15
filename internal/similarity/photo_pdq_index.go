package similarity

import (
	"context"
	"encoding/binary"
	"math/bits"
)

const (
	pdqStride   = 32
	pdqVariants = 8
)

type pdqRow struct {
	id    uint
	uid   string
	owner int
	data  []byte
}

// Adjacent buckets store originals and transforms of each 16-bit value.
// Each posting packs the file row and the three-bit variant number.
type pdqBlock struct {
	offset      int
	start, refs []uint32
}

type pdqIndex struct {
	rows   []pdqRow
	blocks []pdqBlock
}

// newPDQIndex uses counting sort for each disjoint block of the signature.
func newPDQIndex(ctx context.Context, files []photoMatchFile, owners []int, radius int) *pdqIndex {
	if len(files) > int(^uint32(0)/pdqVariants) {
		return nil
	}
	index := &pdqIndex{rows: make([]pdqRow, 0, len(files))}
	for i, file := range files {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil
		}
		data := file.Prints["pdq"].data
		if len(data) == pdqStride*pdqVariants {
			index.rows = append(index.rows, pdqRow{file.ID, file.Item.FileUID, owners[i], data})
		}
	}
	if len(index.rows) == 0 {
		return nil
	}
	k := min(16, radius+1)
	index.blocks = make([]pdqBlock, k)
	for n := range index.blocks {
		b := &index.blocks[n]
		b.offset = 2 * (16 * (2*n + 1) / (2 * k))
		b.start = make([]uint32, 2*(1<<16)+1)
		b.refs = make([]uint32, len(index.rows)*pdqVariants)
		for pass := range 2 {
			for i, row := range index.rows {
				if i%1024 == 0 && ctx.Err() != nil {
					return nil
				}
				for variant := range pdqVariants {
					at := b.offset + variant*pdqStride
					bucket := 2 * int(binary.BigEndian.Uint16(row.data[at:]))
					if variant != 0 {
						bucket++
					}
					if pass == 0 {
						b.start[bucket]++
					} else {
						b.start[bucket]--
						b.refs[b.start[bucket]] = uint32(i*pdqVariants + variant)
					}
				}
			}
			if pass == 0 {
				for i := 1; i < len(b.start); i++ {
					b.start[i] += b.start[i-1]
				}
			}
		}
	}
	return index
}

// bytes estimates retained index storage. The catalog already owns the hashes.
func (index *pdqIndex) bytes() int {
	size := cap(index.rows)*64 + cap(index.blocks)*64
	for _, b := range index.blocks {
		size += 4 * (cap(b.start) + cap(b.refs))
	}
	return size
}

// pdqWithin rejects most false postings after the first two machine words.
func pdqWithin(a, b []byte, radius int) bool {
	for pos := 0; pos < pdqStride; pos += 8 {
		radius -= bits.OnesCount64(binary.LittleEndian.Uint64(a[pos:]) ^ binary.LittleEndian.Uint64(b[pos:]))
		if radius < 0 {
			return false
		}
	}
	return true
}

// candidates compares the earlier scanner file's eight variants only against
// the later file's original. The regular scorer still determines the best
// transform, upper limit, quorum and physical witness for each matching owner.
func (index *pdqIndex) candidates(files []photoMatchFile, radius, budget int) (map[int]struct{}, bool) {
	found := make(map[int]struct{})
	for _, file := range files {
		data := file.Prints["pdq"].data
		for start := 0; start < len(data); start += pdqStride {
			hash := data[start : start+pdqStride]
			for i, block := range index.blocks {
				// A miss in every probed block costs at least radius+1 bits.
				probes := 1
				if i < radius+1-len(index.blocks) {
					probes += 16
				}
				value := int(binary.BigEndian.Uint16(hash[block.offset:]))
				for probe := range probes {
					bucket := 2 * value
					if probe > 0 {
						bucket ^= 1 << probe
					}
					end := bucket + 1
					if start == 0 {
						end++
					}
					hits := block.refs[block.start[bucket]:block.start[end]]
					budget -= len(hits)
					if budget < 0 {
						return nil, false
					}
					for _, ref := range hits {
						row := &index.rows[ref/pdqVariants]
						variant := int(ref % pdqVariants)
						if start != 0 || variant != 0 {
							first := file.ID < row.id || file.ID == row.id && file.Item.FileUID < row.uid
							if first != (start != 0) {
								continue
							}
						}
						if pdqWithin(hash, row.data[variant*pdqStride:], radius) {
							found[row.owner] = struct{}{}
						}
					}
				}
			}
		}
	}
	return found, true
}
