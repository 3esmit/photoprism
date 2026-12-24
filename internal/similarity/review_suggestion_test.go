package similarity

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
)

func TestGroupReviewSuggestion(t *testing.T) {
	conf := config.NewIsolatedTestConfig("group-suggestion", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	var files [2]entity.File
	for i := range files {
		photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		files[i] = entity.File{
			FileUID: rnd.GenerateUID('f'), PhotoUID: photo.PhotoUID, PhotoID: photo.ID,
			FileName: fmt.Sprintf("%d.jpg", i), FileHash: fmt.Sprintf("%040x", i+1),
			FileRoot: entity.RootOriginals, MediaType: entity.MediaImage,
			FileWidth: 1800, FileHeight: 1200, FileSize: 512,
		}
		require.NoError(t, db.Create(&files[i]).Error)
	}
	require.NoError(t, db.Create(&entity.SimilarityScan{
		Algorithm: "dhash", Generation: "fixture", Manifest: "complete", Minimum: 90,
	}).Error)
	match := entity.SimilarityMatch{
		Algorithm: "dhash", Generation: "fixture", Score: 99,
		LeftUID: files[0].FileUID, LeftHash: files[0].FileHash, RightUID: files[1].FileUID, RightHash: files[1].FileHash,
	}
	require.NoError(t, db.Create(&match).Error)
	other := rnd.GenerateUID('p')
	require.NoError(t, db.Create(&entity.SimilarityStackMember{PhotoUID: other, CenterUID: other}).Error)

	filter := Filter{Minimum: map[string]float64{"dhash": 90}, Quorum: 1}
	page, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, page.Groups, 1)
	group := page.Groups[0]
	request := ReviewRequest{Version: group.Version, Confirmations: 1, Filter: &filter}
	lookup := func(_ *gorm.DB, s *entity.Session, f Filter, version string) (Group, bool) {
		require.Nil(t, s)
		require.Equal(t, filter, f)
		require.Equal(t, group.Version, version)
		return group, true
	}
	finding, err := resolveReviewGroup(db, nil, request, lookup)
	require.NoError(t, err)
	require.True(t, finding.cachedSuggestion)
	require.NotContains(t, finding.centers, other)
	preview, _, err := applyFinding(db, nil, request, finding, true, true)
	require.NoError(t, err)
	require.Len(t, preview.Captures, 2)
	miss := func(*gorm.DB, *entity.Session, Filter, string) (Group, bool) { return Group{}, false }
	fresh, err := resolveReviewGroup(db, nil, request, miss)
	require.NoError(t, err)
	require.False(t, fresh.cachedSuggestion)
	expected, _, err := applyFinding(db, nil, request, fresh, true, true)
	require.NoError(t, err)
	require.Equal(t, expected, preview)

	// A stale version must never authorize a write or a changed selection.
	require.NoError(t, db.Delete(&match).Error)
	for _, changed := range []ReviewRequest{
		{Action: reviewStack, Revision: preview.Revision},
		{Action: reviewIgnore, Revision: preview.Revision},
		{Parts: []ReviewPart{}},
		{Selected: []string{files[0].PhotoUID}},
	} {
		changed.Filter, changed.Version, changed.Confirmations = &filter, group.Version, 1
		_, err = resolveReviewGroup(db, nil, changed, func(*gorm.DB, *entity.Session, Filter, string) (Group, bool) {
			t.Fatal("unexpected cache lookup")
			return group, true
		})
		require.ErrorContains(t, err, "finding has changed")
	}

	// Even with an earlier cache hit, never read OCR from an obsolete path.
	require.NoError(t, db.Model(&files[0]).UpdateColumn("file_name", "moved.jpg").Error)
	_, _, err = applyFinding(db, nil, request, finding, true, true)
	require.ErrorContains(t, err, "finding has changed")
	require.NoError(t, db.Model(&files[0]).UpdateColumn("file_missing", true).Error)
	_, _, err = applyFinding(db, nil, request, finding, true, true)
	require.ErrorContains(t, err, "no longer available")
}
