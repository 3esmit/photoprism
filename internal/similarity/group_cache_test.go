package similarity

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/stretchr/testify/require"
)

func TestPhotoColumns(t *testing.T) {
	conf := config.NewIsolatedTestConfig("photo-columns", t.TempDir(), true)
	conf.RegisterDb()
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	require.NoError(t, db.AutoMigrate(&entity.SimilarityPrint{}))
	gs := &groupSource{byFile: map[string]int{"a": 0, "b": 1, "c": 2}, revisions: []string{"r1", "r2", "r3"}}
	var files []photoMatchFile
	for i, uid := range []string{"c", "a", "b"} {
		files = gs.photos.include(files, uint(i+1), Item{UID: uid, FileUID: uid, Hash: uid, Name: uid + ".jpg", Kind: "photo"}, "image/jpeg")
	}
	require.NoError(t, gs.photos.init(files, gs))
	for _, uid := range []string{"a", "b", "not-visible"} {
		p := entity.SimilarityPrint{Algorithm: "dhash", FileUID: uid, Revision: "r1", Data: []byte(`[["0",["0000000000000000"]]]`)}
		require.NoError(t, db.Create(&p).Error)
	}
	col, err := gs.photos.loadAt(db, "dhash", "v1")
	require.NoError(t, err)
	require.Equal(t, PhotoCoverage{Eligible: 3, Indexed: 1, Stale: 1, Missing: 1}, col.coverage)
	require.Len(t, col.signatures[0].data, 8)
	require.Empty(t, col.signatures[1].data)
	require.NoError(t, db.Model(&entity.SimilarityPrint{}).Where("file_uid=?", "b").Update("revision", "r2").Error)
	again, err := gs.photos.loadAt(db, "dhash", "v1")
	require.NoError(t, err)
	require.Same(t, col, again)
	fresh, err := gs.photos.loadAt(db, "dhash", "v2")
	require.NoError(t, err)
	require.Equal(t, 2, fresh.coverage.Indexed)
	require.Equal(t, 1, col.coverage.Indexed)
}

func TestCachedResultPages(t *testing.T) {
	key := groupCacheKey{owner: "a", epoch: "v1", query: "photo"}
	r := Result{Total: 3, Groups: []Group{{Version: "A"}, {Version: "B"}, {Version: "C"}}}
	saveRanking(key, r)
	cached, ok := cachedRankingFor(key)
	require.True(t, ok)
	require.Equal(t, 3, cached.Total)
	require.Equal(t, "B", resultPage(cached, Filter{Offset: 1, Count: 1}).Groups[0].Version)
	require.Empty(t, resultPage(cached, Filter{Offset: 200, Count: 25}).Groups)
	key.owner = "b"
	_, ok = cachedRankingFor(key)
	require.False(t, ok)
	key.owner, key.epoch = "a", "v2"
	_, ok = cachedRankingFor(key)
	require.False(t, ok)
}

func TestColorIndexRoundTrip(t *testing.T) {
	code, ok := colorCode([]byte(`[["0",["3ffffffffff"]]]`))
	require.True(t, ok)
	require.Equal(t, uint64(1<<42-1), code)
	for _, raw := range []string{`[["0",["40000000000"]]]`, `[["0",["foo"]]]`, `[]`, `null`, `[["0",["00000000000","00000000001"]]]`} {
		_, ok = colorCode([]byte(raw))
		require.False(t, ok)
	}
	conf := config.NewIsolatedTestConfig("color-index", t.TempDir(), true)
	conf.RegisterDb()
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	require.NoError(t, db.AutoMigrate(&entity.SimilarityScan{}, &colorRecord{}))
	setting := entity.SimilarityScan{Generation: "first", Algorithm: "colorhash", Minimum: 94}
	records := []colorRecord{{FileID: 2, FileUID: "b", FileHash: "B", Code: code}, {FileID: 1, FileUID: "a", FileHash: "A", Code: 0}}
	require.NoError(t, publishColors(db, "", setting, records))
	gs := &groupSource{entries: []Item{{FileUID: "a", Hash: "A", Kind: "photo"}, {FileUID: "b", Hash: "B", Kind: "photo"}}, byFile: map[string]int{"a": 0, "b": 1}}
	colors, err := readPublishedColors(db, setting, gs)
	require.NoError(t, err)
	require.Len(t, colors, 2)
	require.Equal(t, "a", colors[0].FileUID)
	gs.entries[1].Hash = "changed"
	colors, err = readPublishedColors(db, setting, gs)
	require.NoError(t, err)
	require.Len(t, colors, 1)
	next := setting
	next.Generation = "second"
	require.Error(t, publishColors(db, "stale", next, nil))
	require.NoError(t, publishColors(db, "first", next, nil))
	colors, err = readPublishedColors(db, setting, gs)
	require.NoError(t, err)
	require.Empty(t, colors)
}

func TestColorIndexNeighbors(t *testing.T) {
	colors := make([]colorItem, 1010)
	for i := range colors {
		colors[i] = colorItem{Item: Item{UID: fmt.Sprintf("p%d", i), FileUID: fmt.Sprintf("f%d", i), Kind: "photo"}, Code: uint64(i)}
	}
	cache := nearbyColors(t.Context(), colors)
	require.NotEmpty(t, cache)
	for _, pair := range [][2]float64{{94, 100}, {94, 99}, {100, 100}, {85, 98}} {
		filter := Filter{Minimum: map[string]float64{"colorhash": pair[0]}, Maximum: map[string]float64{"colorhash": pair[1]}, Quorum: 1}
		direct, err := (&sparseRank{}).rankWithColor(t.Context(), filter, nil, colors, nil, nil)
		require.NoError(t, err)
		accelerated, err := (&sparseRank{nearby: cache}).rankWithColor(t.Context(), filter, nil, colors, nil, nil)
		require.NoError(t, err)
		require.Equal(t, direct, accelerated)
	}
}

// Reference implementation used by differential tests of both rankers.
// rank resolves overlapping stars deterministically before applying the display sort.
func rank(items map[string]Item, votes map[pair]map[string]Evidence, f Filter, distinct distinctPhotos) []Group {
	neighbors := map[string][]Member{}
	for p, m := range votes {
		if len(m) < f.Quorum {
			continue
		}
		es := make([]Evidence, 0, len(m))
		mean := 0.0
		for _, e := range m {
			es = append(es, e)
		}
		sort.Slice(es, func(i, j int) bool { return es[i].Algorithm < es[j].Algorithm })
		for _, e := range es {
			mean += e.Score
		}
		mean /= float64(len(es))
		for _, ids := range [][2]string{{p.left, p.right}, {p.right, p.left}} {
			i := items[ids[0]]
			if i.Copy || f.Kind != "all" && f.Kind != "" && (i.Kind != f.Kind || items[ids[1]].Kind != f.Kind) {
				continue
			}
			neighbors[ids[0]] = append(neighbors[ids[0]], Member{items[ids[1]], es, mean})
		}
	}
	groups := make([]Group, 0, len(neighbors))
	for uid, m := range neighbors {
		sort.Slice(m, func(i, j int) bool { return better(m[i], m[j]) })
		seen := map[string]bool{}
		selected := m[:0]
		for _, member := range m {
			if !seen[member.UID] {
				selected = append(selected, member)
				seen[member.UID] = true
			}
		}
		groups = append(groups, Group{Center: items[uid], Members: selected})
	}
	order := func(a, b Group, count bool) bool {
		if count && len(a.Members) != len(b.Members) {
			return len(a.Members) > len(b.Members)
		}
		x, y := a.Members[0], b.Members[0]
		x.UID, x.FileUID = a.Center.UID, a.Center.FileUID
		y.UID, y.FileUID = b.Center.UID, b.Center.FileUID
		return better(x, y)
	}
	sort.Slice(groups, func(i, j int) bool { return order(groups[i], groups[j], true) })
	claimed := map[string]bool{}
	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		if claimed[g.Center.UID] {
			continue
		}
		kept := g.Members[:0]
		for _, m := range g.Members {
			if !claimed[m.UID] && (len(distinct[photoIdentity(m.Item)]) == 0 || !slices.ContainsFunc(kept, func(previous Member) bool {
				return distinct.separates(previous.Item, m.Item)
			})) {
				kept = append(kept, m)
			}
		}
		if len(kept) == 0 {
			continue
		}
		g.Members = kept
		g.PreferredUID = preferredPhoto(g)
		claimed[g.Center.UID] = true
		for _, m := range kept {
			claimed[m.UID] = true
		}
		data, _ := json.Marshal(g)
		g.Version = fmt.Sprintf("%x", sha256.Sum256(data))
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return order(out[i], out[j], f.Order == "count") })
	return out
}
