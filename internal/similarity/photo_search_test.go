package similarity

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/stretchr/testify/require"
)

func TestPhotoPairReviewLifecycle(t *testing.T) {
	conf := config.NewIsolatedTestConfig("visual-pair-review", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	ctx := context.Background()
	version := fingerprintVersion()
	// The first four photos match. The fifth has a corrupt dHash, the sixth an
	// old source revision, and the last has no dHash.
	for i := 1; i <= 7; i++ {
		photo := entity.Photo{PhotoUID: fmt.Sprintf("p%015d", i), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{PhotoUID: photo.PhotoUID, PhotoID: photo.ID, FileUID: fmt.Sprintf("f%015d", i), FileName: fmt.Sprintf("sample-%d.jpg", i), FileHash: fmt.Sprintf("%040x", i), FileMime: "image/jpeg", FileRoot: entity.RootOriginals, MediaType: entity.MediaImage}
		require.NoError(t, db.Create(&file).Error)
		rev := inputRevision(version+file.FileHash, "", "")
		for _, id := range []string{"dhash", "ahash"} {
			var data = []byte(`[["0",["0000000000000000"]]]`)
			stored := rev
			if id == "dhash" {
				switch i {
				case 5:
					data = []byte(`null`)
				case 6:
					stored = "obsolete"
				case 7:
					continue
				}
			}
			require.NoError(t, db.Create(&entity.SimilarityPrint{Algorithm: id, FileUID: file.FileUID, Revision: stored, Data: data}).Error)
		}
	}
	for source, want := range map[string][]string{"": {"ahash", "dhash"}, "f000000000000005": {"ahash"}, "f000000000000006": {"ahash"}, "f000000000000007": {"ahash"}, "absent": {}} {
		got, err := PhotoAlgorithms(ctx, conf, nil, source)
		require.NoError(t, err)
		require.ElementsMatch(t, want, got)
	}
	found, err := GroupAlgorithms(db, nil, "photo")
	require.NoError(t, err)
	require.Empty(t, found)
	require.NoError(t, db.Create(&entity.SimilarityScan{Algorithm: "dhash", Generation: "published"}).Error)
	match := entity.SimilarityMatch{Algorithm: "dhash", Generation: "published", LeftUID: "f000000000000001", RightUID: "f000000000000002", LeftHash: fmt.Sprintf("%040x", 1), RightHash: fmt.Sprintf("%040x", 2), Score: 99}
	require.NoError(t, db.Create(&match).Error)
	found, err = GroupAlgorithms(db, nil, "photo")
	require.NoError(t, err)
	require.Equal(t, []string{"dhash"}, found)
	found, err = GroupAlgorithms(db, nil, "video")
	require.NoError(t, err)
	require.Empty(t, found)
	q := PhotoPairQuery{Algorithms: []string{"dhash", "ahash"}, Minimum: map[string]float64{"dhash": 100, "ahash": 100}, Quorum: 2, Count: 1, Stack: "unstacked"}
	page, err := SearchPhotoPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.Len(t, page.Pairs, 1)
	require.NotEmpty(t, page.Next)
	require.Equal(t, PhotoCoverage{Eligible: 7, Indexed: 4, Missing: 1, Stale: 2}, *page.Coverage["dhash"])
	p := page.Pairs[0]
	require.Len(t, p.Votes, 2)
	q.Cursor = page.Next
	next, err := SearchPhotoPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.NotEqual(t, p.Version, next.Pairs[0].Version)
	q.Quorum = 1
	_, err = SearchPhotoPairs(ctx, conf, nil, q)
	require.ErrorIs(t, err, ErrPairCursor)
	q.Cursor = ""
	q.Quorum = 2
	req := PhotoStackRequest{Filter: q, Left: p.Left.FileUID, Right: p.Right.FileUID, LeftHash: p.Left.Hash, RightHash: p.Right.Hash, Preferred: p.Right.UID, Version: p.Version}
	guest := &entity.Session{}
	guest.SetUser(entity.UserFixtures.Pointer("guest"))
	found, err = PhotoAlgorithms(ctx, conf, guest, "")
	require.NoError(t, err)
	require.Empty(t, found)
	found, err = GroupAlgorithms(db, guest, "photo")
	require.NoError(t, err)
	require.Empty(t, found)
	require.Error(t, StackPhotoPair(ctx, conf, guest, req))
	guestPage, err := SearchPhotoPairs(ctx, conf, guest, q)
	require.NoError(t, err)
	require.Empty(t, guestPage.Pairs)
	require.Zero(t, guestPage.Coverage["dhash"].Eligible)
	require.NoError(t, db.Model(&entity.SimilarityPrint{}).Where("algorithm=? AND file_uid=?", "ahash", req.Left).Update("revision", "changed").Error)
	require.Error(t, StackPhotoPair(ctx, conf, nil, req))
	require.NoError(t, db.Model(&entity.SimilarityPrint{}).Where("algorithm=? AND file_uid=?", "ahash", req.Left).Update("revision", inputRevision(version+p.Left.Hash, "", "")).Error)
	require.NoError(t, StackPhotoPair(ctx, conf, nil, req))
	require.Error(t, StackPhotoPair(ctx, conf, nil, req))
	centers, err := stackCenters(db)
	require.NoError(t, err)
	require.Equal(t, p.Right.UID, centers[p.Left.UID])
	q.Stack = "stacked"
	stacked, err := SearchPhotoPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.Len(t, stacked.Pairs, 1)
	require.True(t, stacked.Pairs[0].Stacked)
	q.Stack = "unstacked"
	q.FileUID = "f000000000000005"
	partial, err := SearchPhotoPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.False(t, partial.SourceReady)
	require.Empty(t, partial.Pairs)
	q.FileUID = ""
	result, err := StackAllPhotoPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.Positive(t, result.Added)
	q.FileUID = "absent"
	_, err = SearchPhotoPairs(ctx, conf, nil, q)
	require.ErrorIs(t, err, ErrPairSource)
}

func TestPhotoProgressIsSessionScoped(t *testing.T) {
	ctx, end, err := BeginPhotoRequest(context.Background(), "first", "run")
	require.NoError(t, err)
	photoPairProgress(ctx, 3, 8)
	p, ok := PhotoRequestProgress("first", "run")
	require.True(t, ok)
	require.Equal(t, PhotoProgress{3, 8}, p)
	_, ok = PhotoRequestProgress("second", "run")
	require.False(t, ok)
	end()
	_, ok = PhotoRequestProgress("first", "run")
	require.False(t, ok)
}

func TestPhotoCursorEncodesNativeFiles(t *testing.T) {
	q := PhotoPairQuery{Quorum: 1, Count: 25}
	f, err := q.filter()
	require.NoError(t, err)
	p := photoMatchPosition{Native: true, Left: "p1", Right: "f1/f2"}
	token := photoCursor(photoFilterKey(q, f), p)
	got, err := parsePhotoCursor(token, photoFilterKey(q, f))
	require.NoError(t, err)
	require.Equal(t, p, got)
	data, _ := json.Marshal(PhotoPairQuery{Algorithms: []string{"vpdq"}, Count: 25, Quorum: 1})
	var invalid PhotoPairQuery
	require.NoError(t, json.Unmarshal(data, &invalid))
	require.Error(t, invalid.Validate())
}
