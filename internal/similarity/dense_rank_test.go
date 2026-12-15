package similarity

import (
	"context"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRankWithColor compares every output field and version with an exhaustive
// scan through the original pair-vote ranker. File order differs from UID order.
func TestRankWithColor(t *testing.T) {
	random := rand.New(rand.NewPCG(41, 97))
	for trial := range 180 {
		minimum, maximum := 94.0, 100.0
		switch trial % 5 {
		case 1:
			minimum = 100
		case 2:
			maximum = 99
		case 3:
			minimum = 0
		case 4:
			minimum, maximum = 80, 95
		}
		f := Filter{
			Minimum: map[string]float64{"colorhash": minimum, "dhash": 90, "pdq": 90},
			Maximum: map[string]float64{"colorhash": maximum},
			Stack:   []string{"all", "unstacked", "stacked"}[trial/5%3],
			Order:   []string{"match", "count"}[trial/15%2],
			Quorum:  []int{1, 1, 2, 3}[trial/30%4],
			Kind:    []string{"all", "photo", "all", "photo", "video"}[random.IntN(5)],
		}
		centers := map[string]string{"p0": "p0", "p1": "p0", "p3": "p3", "p8": "p3", "p9": "p3"}
		excluded := map[pair]bool{{"p1", "p2"}: true, {"p0", "p4"}: true, {"f24", "f25"}: true}
		distinct := distinctPhotos{
			"p0": {"p4": true, "p5": true}, "p4": {"p0": true}, "p5": {"p0": true},
			"p2": {"p3": true}, "p3": {"p2": true},
		}
		var colors []colorItem
		for i := range 26 {
			item := Item{
				UID: fmt.Sprintf("p%d", i/2), FileUID: fmt.Sprintf("f%02d", 25-i), Kind: "photo",
				Width: random.IntN(3500), Height: 2100, Hash: fmt.Sprintf("h%d", random.IntN(6)),
			}
			code := random.Uint64() & 31
			if i < 5 {
				code = 0
			} else if i == 5 {
				code = 1<<42 - 1
			}
			colors = append(colors, colorItem{Item: item, Code: code})
		}
		items := make(map[string]Item)
		votes := make(map[pair]map[string]Evidence)
		var graph sparseRank
		add := func(a, b Item, e Evidence) {
			if excluded[findingPairKey(a, b)] || distinct.separates(a, b) || !acceptStack(f.Stack, sameStack(a, b, centers)) {
				return
			}
			left, right := a.FileUID, b.FileUID
			if a.UID == b.UID {
				a.LibraryUID, b.LibraryUID = a.UID, b.UID
				a.UID, b.UID = left, right
				left, right = "native/"+left, "native/"+right
			}
			if b.Copy {
				right = b.UID
			}
			if e.Algorithm != "colorhash" {
				graph.add(a, b, e)
			}
			items[left], items[right] = a, b
			if left > right {
				left, right = right, left
			}
			p := pair{left, right}
			if votes[p] == nil {
				votes[p] = make(map[string]Evidence)
			}
			votes[p][e.Algorithm] = e
		}
		if trial%2 == 0 {
			for i, a := range colors {
				for _, b := range colors[i+1:] {
					for _, id := range []string{"dhash", "pdq"} {
						if random.IntN(5) == 0 {
							add(a.Item, b.Item, Evidence{Algorithm: id, Score: float64(90 + random.IntN(11))})
						}
					}
				}
			}
			add(colors[0].Item, Item{UID: "copy-1", Copy: true, Kind: "photo"}, Evidence{Algorithm: "sha1", Score: 100})
			if trial%4 == 0 {
				// Some file versions have other votes but no published color.
				colors = append(colors[:3], colors[8:]...)
			}
		}
		actual, err := graph.rankWithColor(t.Context(), f, distinct, colors, centers, excluded)
		require.NoError(t, err)
		for i, a := range colors {
			for _, b := range colors[i+1:] {
				d := bits.OnesCount64(a.Code ^ b.Code)
				score := 100 * (1 - float64(d)/42)
				if score > 0 && score >= minimum && score <= maximum {
					add(a.Item, b.Item, Evidence{Algorithm: "colorhash", Score: score, Native: float64(d),
						Detail: "0 / 0", LeftFile: a.FileUID, RightFile: b.FileUID})
				}
			}
		}
		expected := rank(items, votes, f, distinct)
		require.Equal(t, expected, actual, "trial %d, filter %+v", trial, f)
	}
}

func TestRankWithColorCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var graph sparseRank
	_, err := graph.rankWithColor(ctx, Filter{}, nil, nil, nil, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func BenchmarkRankWithColor(b *testing.B) {
	colors := make([]colorItem, 74000)
	for i := range colors {
		// One large monochromatic class alone represents 200 million pairs.
		var code uint64
		if i >= 20000 {
			code = uint64(1+i%11999) * 0x9e3779b97f4a7c15 & (1<<42 - 1)
		}
		colors[i] = colorItem{Item: Item{
			UID: fmt.Sprintf("p%016d", i), FileUID: fmt.Sprintf("f%016d", i),
			Kind: "photo", Hash: fmt.Sprintf("%040x", i), Name: fmt.Sprintf("images/%d.jpg", i),
		}, Code: code}
	}
	for _, minimum := range []float64{94, 100} {
		b.Run(fmt.Sprintf("%.0f", minimum), func(b *testing.B) {
			f := Filter{Quorum: 1, Minimum: map[string]float64{"colorhash": minimum}}
			var graph sparseRank
			b.ReportAllocs()
			for b.Loop() {
				groups, err := graph.rankWithColor(b.Context(), f, nil, colors, nil, nil)
				if err != nil || len(groups) != 12000 {
					b.Fatalf("unexpected result (%d groups, error %v)", len(groups), err)
				}
			}
		})
	}
}
