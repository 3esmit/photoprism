package similarity

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
)

func TestInferSimilarityReview(t *testing.T) {
	first := reviewCapture{FileHash: "a", FileWidth: 3000, FileHeight: 2000, FileCodec: "jpeg",
		FileOrientation: 1, TakenAt: time.Now(), TakenSrc: entity.SrcMeta, CameraID: 2, LensID: 2, PhotoFocalLength: 26}
	second := first
	second.FileHash = "b"
	second.TakenAt = first.TakenAt.Add(2 * time.Second)
	for _, tc := range []struct {
		name, action, reason string
		change               func(*reviewCapture)
	}{
		{"burst", reviewSequence, "burst", func(*reviewCapture) {}},
		{"hash", reviewStack, "same_hash", func(c *reviewCapture) { c.FileHash = first.FileHash }},
		{"dimensions", reviewStack, "different_dimensions", func(c *reviewCapture) { c.FileWidth /= 2 }},
		{"source", reviewStack, "missing_metadata", func(c *reviewCapture) { c.TakenSrc = entity.SrcAuto }},
		{"profile", reviewStack, "different_profile", func(c *reviewCapture) { c.FileColorProfile = "Display P3" }},
		{"camera", reviewStack, "different_camera", func(c *reviewCapture) { c.CameraID++ }},
		{"time", reviewStack, "different_time", func(c *reviewCapture) { c.TakenAt = first.TakenAt.Add(12 * time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := second
			tc.change(&got)
			action, reason := inferReview([]reviewCapture{first, got}, true)
			require.Equal(t, tc.action, action)
			require.Equal(t, tc.reason, reason)
		})
	}
}

func TestReviewFindingKeepsExcludedFilesAndScopesDecisions(t *testing.T) {
	conf := config.NewIsolatedTestConfig("review-finding", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	now := time.Now().Truncate(time.Second)
	files := make([]entity.File, 3)
	for i := range files {
		taken := now.Add(time.Duration(i) * time.Second)
		photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage, TakenAt: taken,
			TakenAtLocal: taken, TakenSrc: entity.SrcMeta, CameraID: 2, LensID: 2, PhotoFocalLength: 26}
		require.NoError(t, db.Create(&photo).Error)
		files[i] = entity.File{FileUID: rnd.GenerateUID('f'), PhotoUID: photo.PhotoUID, PhotoID: photo.ID,
			FileName: fmt.Sprintf("%d.jpg", i), FileHash: fmt.Sprintf("%040x", i+1),
			FileRoot: entity.RootOriginals, MediaType: entity.MediaImage, FileWidth: 3000, FileHeight: 2000, FileCodec: "jpeg"}
		require.NoError(t, db.Create(&files[i]).Error)
	}
	require.NoError(t, db.Create(&entity.SimilarityScan{Algorithm: "dhash", Generation: "fixture", Manifest: "complete", Minimum: 90}).Error)
	for _, file := range files[1:] {
		require.NoError(t, db.Create(&entity.SimilarityMatch{Algorithm: "dhash", Generation: "fixture", Score: 99,
			LeftUID: files[0].FileUID, LeftHash: files[0].FileHash, RightUID: file.FileUID, RightHash: file.FileHash}).Error)
	}
	filter := Filter{Minimum: map[string]float64{"dhash": 90}, Quorum: 1}
	page, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups, 1)
	request := ReviewRequest{Version: page.Groups[0].Version, Confirmations: 1, Filter: &filter,
		Selected: []string{files[0].PhotoUID, files[1].PhotoUID}}
	ctx := context.Background()
	t.Run("unreadable text requires an individual decision", func(t *testing.T) {
		scoped := WithTextReview(ctx, conf)
		r, _, err := ReviewFinding(scoped, conf, nil, request, true)
		require.NoError(t, err)
		require.Equal(t, "review", r.Default)
		mutation := request
		mutation.Action, mutation.Revision = "default", r.Revision
		_, _, err = ReviewFinding(scoped, conf, nil, mutation, true)
		require.ErrorIs(t, err, errTextReview)
		for _, action := range []string{reviewStack, reviewSequence} {
			b, _, err := ReviewBatch(scoped, conf, nil, BatchReviewRequest{Action: action, Filter: &filter, Confirmations: 1, Versions: []string{request.Version}}, true)
			require.NoError(t, err)
			require.Zero(t, b.Applied)
			require.Equal(t, 1, b.Skipped)
		}
	})
	preview, _, err := ReviewFinding(ctx, conf, nil, request, true)
	require.NoError(t, err)
	require.Equal(t, reviewSequence, preview.Default)
	require.Len(t, preview.Eligible, 3)
	request.Revision, request.Action = "stale", "default"
	_, _, err = ReviewFinding(ctx, conf, nil, request, true)
	require.Error(t, err)
	request.Revision = preview.Revision
	result, album, err := ReviewFinding(ctx, conf, nil, request, true)
	require.NoError(t, err)
	require.Equal(t, album.AlbumUID, result.AlbumUID)
	var members []entity.PhotoAlbum
	require.NoError(t, db.Where("album_uid = ?", album.AlbumUID).Order(clause.OrderByColumn{Column: clause.Column{Name: "order"}}).Find(&members).Error)
	require.Len(t, members, 2)
	require.Equal(t, files[0].PhotoUID, members[0].PhotoUID)
	require.Equal(t, files[1].PhotoUID, members[1].PhotoUID)
	visible, err := reviewDecisions(db, nil, false)
	require.NoError(t, err)
	require.Len(t, visible, 1)
	other, err := reviewDecisions(db, &entity.Session{UserUID: "another"}, false)
	require.NoError(t, err)
	require.Empty(t, other)
	page, err = Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups[0].Members, 1)
	require.ElementsMatch(t, []string{files[0].PhotoUID, files[2].PhotoUID},
		[]string{page.Groups[0].Center.UID, page.Groups[0].Members[0].UID})

	t.Run("combine revalidates overrides and honors the chosen primary", func(t *testing.T) {
		g := page.Groups[0]
		batch := BatchReviewRequest{Filter: &filter, Confirmations: 1, Versions: []string{g.Version}, Action: "combine", Choices: map[string]ReviewChoice{}}
		for _, choice := range []ReviewChoice{{Action: "skip"}, {Action: "stack", Revision: "stale"}} {
			batch.Choices[g.Version] = choice
			result, _, err := ReviewBatch(ctx, conf, nil, batch, true)
			require.NoError(t, err)
			require.Equal(t, 1, result.Skipped)
			require.Zero(t, result.Applied)
		}
		plan, _, err := ReviewFinding(ctx, conf, nil, ReviewRequest{Filter: &filter, Confirmations: 1, Version: g.Version}, true)
		require.NoError(t, err)
		require.Equal(t, reviewSequence, plan.Default)
		batch.Choices[g.Version] = ReviewChoice{Action: reviewStack, Revision: plan.Revision, Preferred: g.Members[0].UID}
		result, _, err := ReviewBatch(ctx, conf, nil, batch, true)
		require.NoError(t, err)
		require.Equal(t, 1, result.Stacks, "%+v", result)
		centers, err := stackCenters(db)
		require.NoError(t, err)
		require.Equal(t, g.Members[0].UID, centers[g.Center.UID])
	})
}
