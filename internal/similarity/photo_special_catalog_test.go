package similarity

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
	"time"
)

// BenchmarkPhotoSpecialCatalog exercises the production pager from a cold worker
// until all pages are exhausted. Input catalog construction and IPC are timed;
// the supplied signature records take the place of extraction and DB reads.
func BenchmarkPhotoSpecialCatalog(b *testing.B) {
	if os.Getenv("PHOTOPRISM_TEST_SIMILARITY") == "" {
		b.Skip("requires the similarity runtime")
	}
	const size = 128
	for _, algorithm := range []string{"crop", "radial-variance", "color-moment", "radon"} {
		b.Run(algorithm, func(b *testing.B) {
			rng := rand.New(rand.NewPCG(51, 97))
			files := make([]photoMatchFile, size)
			for i := range files {
				sig, ok := decodePhotoSignature(algorithm, syntheticSpecialRecord(b, rng, algorithm))
				if !ok {
					b.Fatal("invalid synthetic signature")
				}
				// Inject sixteen exact duplicates between distinct photos.
				if i%8 == 7 {
					sig = files[i-1].Prints[algorithm]
				}
				files[i] = photoMatchFile{ID: uint(i + 1), Item: Item{UID: fmt.Sprintf("p%05d", i), FileUID: fmt.Sprintf("f%05d", i)}, Prints: map[string]photoSignature{algorithm: sig}}
			}
			filter := Filter{Minimum: map[string]float64{algorithm: 90}, Quorum: 1}
			var firstTotal time.Duration
			var hits int
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				begin := time.Now()
				c, err := newPhotoMatchCatalog(files, nil, filter)
				if err != nil {
					b.Fatal(err)
				}
				hits = 0
				var pos photoMatchPosition
				for {
					pairs, next, more, err := c.page(context.Background(), "", pos, 5)
					if err != nil {
						c.close()
						b.Fatal(err)
					}
					if pos == (photoMatchPosition{}) {
						firstTotal += time.Since(begin)
					}
					hits += len(pairs)
					if !more {
						break
					}
					if pos == next {
						c.close()
						b.Fatal("cursor did not advance")
					}
					pos = next
				}
				c.close()
				if hits < size/8 {
					b.Fatalf("found only %d pairs, expected at least %d", hits, size/8)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(firstTotal.Microseconds())/(1000*float64(b.N)), "first-page-ms")
			b.ReportMetric(float64(b.Elapsed().Microseconds())/(1000*float64(b.N)), "full-ms")
			b.ReportMetric(float64(hits), "hits")
			b.ReportMetric(size*(size-1)/2, "possible-pairs")
		})
	}
}
