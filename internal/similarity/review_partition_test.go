package similarity

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
)

func TestDistinctSubgroupsAndCheckedBatch(t *testing.T) {
	conf := config.NewIsolatedTestConfig("review-subgroups", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	var files []entity.File
	for i := range 4 {
		photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{FileUID: rnd.GenerateUID('f'), PhotoUID: photo.PhotoUID, PhotoID: photo.ID,
			FileName: fmt.Sprintf("%d.jpg", i), FileHash: fmt.Sprintf("%040x", i+1),
			FileRoot: entity.RootOriginals, MediaType: entity.MediaImage, FileWidth: 3000, FileHeight: 2000}
		require.NoError(t, db.Create(&file).Error)
		files = append(files, file)
	}
	require.NoError(t, db.Create(&entity.SimilarityScan{Algorithm: "dhash", Generation: "fixture", Manifest: "complete", Minimum: 90}).Error)
	for _, ids := range [][2]int{{0, 1}, {0, 2}, {0, 3}, {2, 3}} {
		a, b := files[ids[0]], files[ids[1]]
		require.NoError(t, db.Create(&entity.SimilarityMatch{Algorithm: "dhash", Generation: "fixture", Score: 99,
			LeftUID: a.FileUID, LeftHash: a.FileHash, RightUID: b.FileUID, RightHash: b.FileHash}).Error)
	}
	filter := Filter{Minimum: map[string]float64{"dhash": 90}, Quorum: 1}
	page, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups, 1)
	require.Len(t, page.Groups[0].Members, 3)

	request := ReviewRequest{Filter: &filter, Version: page.Groups[0].Version, Confirmations: 1,
		Parts: []ReviewPart{
			{Selected: []string{files[0].PhotoUID, files[1].PhotoUID}, Stack: true},
			{Selected: []string{files[2].PhotoUID, files[3].PhotoUID}, Stack: true},
		}}
	ctx := context.Background()
	preview, _, err := ReviewFinding(ctx, conf, nil, request, true)
	require.NoError(t, err)
	require.Equal(t, 2, preview.StackCount)
	require.Equal(t, 4, preview.DistinctCount)
	request.Action, request.Revision = reviewPartitionAction, preview.Revision
	_, _, err = ReviewFinding(ctx, conf, nil, request, true)
	require.NoError(t, err)
	centers, err := stackCenters(db)
	require.NoError(t, err)
	require.Equal(t, centers[files[0].PhotoUID], centers[files[1].PhotoUID])
	require.Equal(t, centers[files[2].PhotoUID], centers[files[3].PhotoUID])
	require.NotEqual(t, centers[files[0].PhotoUID], centers[files[2].PhotoUID])

	distinct, err := loadDistinctPhotos(db)
	require.NoError(t, err)
	require.True(t, distinct[files[1].PhotoUID][files[3].PhotoUID])
	require.False(t, distinct[files[0].PhotoUID][files[1].PhotoUID])
	// A saved stack cannot link two photos through another stack member.
	require.ErrorContains(t, db.Transaction(func(tx *gorm.DB) error {
		return saveStack(tx, []string{files[3].PhotoUID}, centers[files[0].PhotoUID])
	}), "marked as distinct")

	page, err = Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups, 2)
	batch, _, err := ReviewBatch(ctx, conf, nil, BatchReviewRequest{Filter: &filter, Confirmations: 1,
		Versions: []string{page.Groups[0].Version}, Action: reviewIgnore}, true)
	require.NoError(t, err)
	require.Equal(t, 1, batch.Applied)
	page, err = Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups, 1)
	filter.IncludeIgnored = true
	page, err = Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups, 2)
}

func TestDistinctPhotosCannotShareACommonAnchorGroup(t *testing.T) {
	items := map[string]Item{
		"a": {UID: "a", Hash: "hash-a"},
		"b": {UID: "b", Hash: "hash-b"},
		"c": {UID: "c", Hash: "hash-c"},
	}
	votes := map[pair]map[string]Evidence{
		{"a", "b"}: {"dhash": {Algorithm: "dhash", Score: 97}},
		{"a", "c"}: {"dhash": {Algorithm: "dhash", Score: 96}},
	}
	groups := rank(items, votes, Filter{Quorum: 1}, distinctPhotos{"b": {"c": true}, "c": {"b": true}})
	require.Len(t, groups, 1)
	require.Len(t, groups[0].Members, 1)
	require.Equal(t, "b", groups[0].Members[0].UID)
}
