package similarity

import (
	"context"
	"fmt"
	"math/bits"
	"math/rand"
	"os"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
	"github.com/stretchr/testify/require"
)

func testCatalog(n int, multi bool) *hashCatalog {
	c := &hashCatalog{}
	rng := rand.New(rand.NewSource(4711))
	for i := 0; i < n; i++ {
		c.starts = append(c.starts, len(c.files))
		h := rng.Uint64()
		if i%7 == 1 {
			h = c.codes[len(c.codes)-1] ^ uint64((1<<uint(i%8))-1)
		}
		copies := 1
		if multi && i%9 == 0 {
			copies = 2
		}
		for j := 0; j < copies; j++ {
			c.files = append(c.files, Item{UID: fmt.Sprintf("p%06d", i), FileUID: fmt.Sprintf("f%06d-%d", i, j)})
			c.codes = append(c.codes, h^uint64(j))
			c.owners = append(c.owners, i)
		}
	}
	c.starts = append(c.starts, len(c.files))
	c.indexBlocks()
	return c
}

// Compare all identities, chosen files and native scores including page boundaries.
func TestDHashExactPairs(t *testing.T) {
	c := testCatalog(268, true)
	c.codes[c.starts[3]] = ^c.codes[0]
	c.indexBlocks()
	for _, min := range []float64{0, 75, 87.5, 90.6, 90.7, 95, 100} {
		for _, source := range []int{-1, 0, 1} {
			t.Run(fmt.Sprintf("%g/%d", min, source), func(t *testing.T) {
				want := []HashPair{}
				for i := 0; i < len(c.starts)-1; i++ {
					if source >= 0 && c.owners[source] != i {
						continue
					}
					for j := 0; j < len(c.starts)-1; j++ {
						if j == i || source < 0 && j < i {
							continue
						}
						var winner HashPair
						for a := c.starts[i]; a < c.starts[i+1]; a++ {
							if source >= 0 && a != source {
								continue
							}
							for b := c.starts[j]; b < c.starts[j+1]; b++ {
								distance := bits.OnesCount64(c.codes[a] ^ c.codes[b])
								score := 100 - float64(distance)*100/64
								if score >= min && score > winner.Score {
									winner = HashPair{Left: c.files[a], Right: c.files[b], Distance: distance, Score: score}
								}
							}
						}
						if winner.Score > 0 {
							want = append(want, winner)
						}
					}
				}
				got := []HashPair{}
				pos := pairPosition{-1, -1}
				for {
					page, next, more, err := c.page(context.Background(), min, source, 19, pos)
					require.NoError(t, err)
					got = append(got, page...)
					if !more {
						break
					}
					require.NotEqual(t, pos, next)
					pos = next
				}
				require.Equal(t, want, got)
			})
		}
	}
}

func TestDHashStoredSignatures(t *testing.T) {
	conf := config.NewIsolatedTestConfig("pairsearch", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { require.NoError(t, conf.CloseDb()) })
	db := conf.Db()
	ids := []string{}
	for i := 0; i < 5; i++ {
		photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{FileUID: rnd.GenerateUID('f'), PhotoID: photo.ID, PhotoUID: photo.PhotoUID, FileName: fmt.Sprintf("%d.jpg", i), FileHash: fmt.Sprintf("%040x", i+1), FileRoot: entity.RootOriginals, MediaType: entity.MediaImage, FilePrimary: true}
		require.NoError(t, db.Create(&file).Error)
		ids = append(ids, file.FileUID)
		if i == 4 {
			continue
		}
		rev := inputRevision(fingerprintVersion()+file.FileHash, "", "")
		if i == 3 {
			rev = "outdated"
		}
		require.NoError(t, db.Create(&entity.SimilarityPrint{Algorithm: "dhash", FileUID: file.FileUID, Revision: rev, Data: []byte(`[["0",["ff11000000000000"]]]`)}).Error)
	}
	ctx := context.Background()
	q := PairQuery{Minimum: 100, Count: 1}
	page, e := SearchPairs(ctx, conf, nil, q)
	require.NoError(t, e)
	require.GreaterOrEqual(t, page.Missing, 1)
	require.GreaterOrEqual(t, page.Verifying, 1)
	require.Eventually(t, func() bool { return !checkingPreviews.Load() }, 5*time.Second, 5*time.Millisecond)
	require.GreaterOrEqual(t, page.Indexed, 3)
	require.Len(t, page.Pairs, 1)
	require.NotEmpty(t, page.Next)
	q.Cursor = page.Next
	second, e := SearchPairs(ctx, conf, nil, q)
	require.NoError(t, e)
	require.NotEqual(t, page.Pairs, second.Pairs)
	q.Minimum = 75
	_, e = SearchPairs(ctx, conf, nil, q)
	require.ErrorIs(t, e, ErrPairCursor)
	q.Cursor = ""
	q.FileUID = ids[0]
	q.Count = 250
	neighbors, e := SearchPairs(ctx, conf, nil, q)
	require.NoError(t, e)
	require.Len(t, neighbors.Pairs, 2)
	q.FileUID = ids[3]
	page, e = SearchPairs(ctx, conf, nil, q)
	require.NoError(t, e)
	require.False(t, page.SourceReady)
	q.FileUID = "does-not-exist"
	_, e = SearchPairs(ctx, conf, nil, q)
	require.ErrorIs(t, e, ErrPairSource)
	var count int64
	require.NoError(t, db.Model(&entity.SimilarityPrint{}).Where("algorithm = ?", packedDHash).Count(&count).Error)
	require.EqualValues(t, 4, count)
}

// Opt in to the reproducible 100k CPU and heap measurement.
func TestDHash100k(t *testing.T) {
	if os.Getenv("PHOTOPRISM_BENCH_DHASH") == "" {
		t.Skip("set PHOTOPRISM_BENCH_DHASH=1")
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	c := testCatalog(100000, false)
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("100k catalog + index: %.1f MiB retained", float64(after.HeapAlloc-before.HeapAlloc)/(1<<20))
	for _, minimum := range []float64{95, 75, 90.6} {
		times := make([]time.Duration, 200)
		for i := range times {
			start := time.Now()
			_, _, _, e := c.page(context.Background(), minimum, (i*487)%100000, 25, pairPosition{-1, -1})
			require.NoError(t, e)
			times[i] = time.Since(start)
		}
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		start := time.Now()
		pos := pairPosition{-1, -1}
		total := 0
		var first time.Duration
		for {
			page, next, more, e := c.page(context.Background(), minimum, -1, 250, pos)
			require.NoError(t, e)
			if total == 0 {
				first = time.Since(start)
			}
			total += len(page)
			if !more {
				break
			}
			pos = next
		}
		t.Logf("%g%% per-file p50=%s p95=%s | global first 250=%s complete=%s pairs=%d", minimum, times[99], times[189], first, time.Since(start), total)
	}
}
