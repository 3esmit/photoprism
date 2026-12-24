package similarity

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSparseRankEquivalence checks complete versions against the map-based reference.
func TestSparseRankEquivalence(t *testing.T) {
	var compact sparseRank
	items := map[string]Item{}
	votes := map[pair]map[string]Evidence{}
	add := func(a, b Item, e Evidence) {
		compact.add(a, b, e)
		p := pair{groupItemKey(a), groupItemKey(b)}
		items[p.left], items[p.right] = a, b
		if p.left > p.right {
			p.left, p.right = p.right, p.left
		}
		if votes[p] == nil {
			votes[p] = map[string]Evidence{}
		}
		old, exists := votes[p][e.Algorithm]
		if e.Algorithm == "vpdq" || strings.HasSuffix(e.Algorithm, "-photo-in-video") {
			files := append(old.Files, [2]string{e.LeftFile, e.RightFile})
			if exists && old.Score >= e.Score {
				e = old
			}
			e.Files = files
			votes[p][e.Algorithm] = e
		} else if !exists || e.Score > old.Score {
			votes[p][e.Algorithm] = e
		}
	}
	distinct := distinctPhotos{"p10": {"p11": true}, "p11": {"p10": true}}
	check := func(filter Filter) {
		require.Equal(t, rank(items, votes, filter, distinct), compact.rank(filter, distinct))
	}
	check(Filter{Quorum: 1})
	a := Item{UID: "video-a", FileUID: "file-a", Kind: "video"}
	b := Item{UID: "video-b", FileUID: "file-b", Kind: "video"}
	for i, score := range []float64{87.5, 92, 92, 91} {
		add(b, a, Evidence{Algorithm: "vpdq", Score: score, Native: float64(i), LeftFile: fmt.Sprintf("left%d", i), RightFile: "other"})
		add(a, b, Evidence{Algorithm: "pdq-photo-in-video", Score: score, Detail: fmt.Sprintf("frame%d", i), LeftFile: "frame", RightFile: fmt.Sprint(i)})
	}
	add(a, b, Evidence{Algorithm: "custom", Score: 98.2, Files: [][2]string{{"one", "two"}}})
	check(Filter{Quorum: 2})
	// Interleave reversed duplicates, tied scores and physical file versions.
	rng := rand.New(rand.NewSource(891))
	files := make([]Item, 150)
	for i := range files {
		kind := "photo"
		if i%7 == 0 {
			kind = "video"
		}
		files[i] = Item{UID: fmt.Sprintf("p%d", i/2), FileUID: fmt.Sprintf("f%d", i), Kind: kind,
			Hash: fmt.Sprint(i), Width: 1200 + i, Height: 800, Size: int64(i * 100)}
	}
	algorithms := []string{"ahash", "dhash", "pdq", "phash"}
	for i := range sparseVoteBatch + 901 {
		x, y := files[rng.Intn(len(files))], files[rng.Intn(len(files))]
		if x.UID == y.UID || distinct.separates(x, y) {
			continue
		}
		add(x, y, Evidence{Algorithm: algorithms[rng.Intn(len(algorithms))],
			Score:  90 + float64(rng.Intn(11))/3,
			Native: float64(i), LeftFile: x.FileUID, RightFile: y.FileUID, Detail: "original"})
	}
	require.Greater(t, compact.n, sparseVoteBatch)
	add(files[2], Item{UID: "copy", Kind: "photo", Copy: true}, Evidence{Algorithm: "sha1", Score: 100})
	x, y := files[2], files[3]
	x.LibraryUID, y.LibraryUID = x.UID, y.UID
	x.UID, y.UID = x.FileUID, y.FileUID
	add(x, y, Evidence{Algorithm: "pdq", Score: 100})
	for _, f := range []Filter{
		{Quorum: 1}, {Quorum: 2, Kind: "photo", Order: "count"},
		{Quorum: 1, Kind: "video"}, {Quorum: 3, Kind: "all"},
		{Quorum: 5, Kind: "all", Order: "count"},
	} {
		check(f)
	}
}

// TestSparseRankVirtualColorVote checks the lexical insertion of an implicit vote.
func TestSparseRankVirtualColorVote(t *testing.T) {
	a, b, c := Item{UID: "a"}, Item{UID: "b"}, Item{UID: "c"}
	var r sparseRank
	r.add(a, b, Evidence{Algorithm: "pdq", Score: 92.3})
	r.add(b, a, Evidence{Algorithm: "ahash", Score: 96.2})
	r.add(c, a, Evidence{Algorithm: "blockhash", Score: 94.5})
	r.add(c, b, Evidence{Algorithm: "ahash", Score: 75})
	r.add(c, b, Evidence{Algorithm: "blockhash", Score: 94.5})
	ids := r.pairOrder()
	color := 95.23809523809523
	rows, scores := r.neighbors(ids, Filter{Quorum: 2}, func(a, b uint32) float64 { return color })
	require.Len(t, rows[0], 2)
	first := scores[rows[0][0].start]
	require.Equal(t, sparseScore{(96.2 + color + 92.3) / 3, 3, 2}, first)
	require.Equal(t, sparseScore{(94.5 + color) / 2, 2, 1}, scores[rows[0][1].start])
	require.Equal(t, sparseScore{(75 + 94.5 + color) / 3, 3, 2}, scores[rows[1][1].start])
	evidence := r.evidence(ids[:first.width], first.count)
	require.Len(t, evidence, 2)
	require.Equal(t, "ahash", evidence[0].Algorithm)
}

// BenchmarkSparseRank3M measures vote ingestion and grouping on 80k files.
func BenchmarkSparseRank3M(b *testing.B) {
	files := make([]Item, 80_000)
	for i := range files {
		files[i] = Item{UID: fmt.Sprintf("p%d", i), FileUID: fmt.Sprintf("f%d", i), Kind: "photo"}
	}
	algorithms := []string{"ahash", "dhash", "pdq"}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		var compact sparseRank
		for i := range 3_000_000 {
			a, other := files[i%len(files)], files[(i+i/len(files)+1)%len(files)]
			compact.add(a, other, Evidence{Algorithm: algorithms[i%3], LeftFile: a.FileUID, RightFile: other.FileUID, Detail: "0 / 0", Score: 99})
		}
		if len(compact.rank(Filter{Quorum: 1}, nil)) == 0 {
			b.Fatal("expected matching groups")
		}
	}
}
