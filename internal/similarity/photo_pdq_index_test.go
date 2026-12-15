package similarity

import (
	"context"
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// pdqTestFiles plants asymmetric hits in both directions of logical photo order.
func pdqTestFiles(n int) []photoMatchFile {
	rng := rand.New(rand.NewSource(186))
	files := make([]photoMatchFile, n)
	for i := range files {
		files[i] = binaryTestFile(uint(i+1), fmt.Sprintf("p%06d", i), fmt.Sprintf("f%06d", i), map[string]byte{"pdq": 0, "ahash": 0})
		rng.Read(files[i].Prints["pdq"].data)
		rng.Read(files[i].Prints["ahash"].data)
	}
	for i := 0; i+1 < n; i += 12 {
		a, b := &files[i], &files[i+1]
		if i%24 == 0 {
			a.ID, b.ID = b.ID, a.ID
			a, b = b, a
		}
		variant := (i/12%7 + 1) * 32
		hash := b.Prints["pdq"].data[:32]
		copy(hash, a.Prints["pdq"].data[variant:])
		// Exactly 30 bits. Only block 14 is found by the one-bit probes at
		// 88%, and the last block differs by one bit with no such probe.
		if i%36 != 0 {
			for j := range 16 {
				hash[2*j] ^= 1
				if j < 14 {
					hash[2*j] ^= 2
				}
			}
		}
		copy(a.Prints["ahash"].data, b.Prints["ahash"].data)
	}
	return files
}

func TestPhotoPDQIndexMatchesExhaustive(t *testing.T) {
	ctx := context.Background()
	files := pdqTestFiles(288)
	files[2].Item.UID = files[1].Item.UID
	files[3].Prints = nil
	files[24].ID = files[25].ID
	copy(files[25].Prints["pdq"].data[:32], files[24].Prints["pdq"].data[32:64])
	// A transform matching another transform cannot establish a PDQ vote.
	copy(files[4].Prints["pdq"].data[32:64], files[5].Prints["pdq"].data[64:96])
	// An upper bound excludes exact copies even when a weaker variant qualifies.
	copy(files[1].Prints["pdq"].data[64:96], files[0].Prints["pdq"].data[:32])
	files[1].Prints["pdq"].data[64] ^= 15
	for _, filter := range []Filter{
		{Minimum: map[string]float64{"pdq": 88}, Quorum: 1},
		{Minimum: map[string]float64{"pdq": 100}, Quorum: 1},
		{Minimum: map[string]float64{"pdq": 88, "ahash": 100}, Maximum: map[string]float64{"pdq": 99}, Quorum: 2},
	} {
		c, err := newPhotoMatchCatalog(files, nil, filter)
		require.NoError(t, err)
		idx := newPhotoBlockIndex(ctx, c.files, c.owners, "pdq", filter.Minimum["pdq"])
		require.NotNil(t, idx)
		require.NotNil(t, idx.pdq)
		require.Positive(t, idx.pdq.bytes())
		for _, source := range []string{"", files[0].Item.FileUID, files[1].Item.FileUID, files[12].Item.FileUID, files[13].Item.FileUID} {
			var after photoMatchPosition
			for {
				c.index = map[string]*photoBlockIndex{"pdq": idx}
				got, next, more, err := c.page(ctx, source, after, 4)
				require.NoError(t, err)
				c.index = map[string]*photoBlockIndex{}
				want, pos, hasNext, err := c.page(ctx, source, after, 4)
				require.NoError(t, err)
				require.Equal(t, want, got)
				require.Equal(t, pos, next)
				require.Equal(t, hasNext, more)
				if !more {
					break
				}
				after = next
			}
		}
		for _, file := range files {
			found, bounded := idx.candidates([]photoMatchFile{file}, "pdq", len(files)/2)
			require.True(t, bounded)
			if file.Item.FileUID == files[4].Item.FileUID {
				require.NotContains(t, found, c.owners[5])
			}
		}
		c.close()
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.Nil(t, newPhotoBlockIndex(canceled, files, make([]int, len(files)), "pdq", 88))
}

// BenchmarkPhotoPDQ88 measures the index and a pair of pages independently.
func BenchmarkPhotoPDQ88(b *testing.B) {
	ctx := context.Background()
	c, err := newPhotoMatchCatalog(pdqTestFiles(46_000), nil, Filter{Minimum: map[string]float64{"pdq": 88}, Quorum: 1})
	require.NoError(b, err)
	defer c.close()
	b.Run("Build", func(b *testing.B) {
		for b.Loop() {
			index := newPhotoBlockIndex(ctx, c.files, c.owners, "pdq", 88)
			b.ReportMetric(float64(index.pdq.bytes())/(1<<20), "MiB/index")
		}
	})
	c.index = map[string]*photoBlockIndex{"pdq": newPhotoBlockIndex(ctx, c.files, c.owners, "pdq", 88)}
	b.Run("TwoPages", func(b *testing.B) {
		for b.Loop() {
			var pos photoMatchPosition
			for range 2 {
				got, next, more, err := c.page(ctx, "", pos, 25)
				if err != nil || !more || len(got) != 25 {
					b.Fatalf("unexpected page with %d pairs: %v", len(got), err)
				}
				pos = next
			}
		}
	})
}
