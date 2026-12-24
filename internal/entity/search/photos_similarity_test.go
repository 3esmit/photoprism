package search

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/form"
)

// TestSimilarityStackSearch includes a persisted similarity center in the library stack filter.
func TestSimilarityStackSearch(t *testing.T) {
	rows, _, err := Photos(form.SearchPhotos{Count: 20, Primary: true})
	require.NoError(t, err)
	require.Greater(t, len(rows), 1)
	center := rows[0].PhotoUID
	var member string
	for _, row := range rows[1:] {
		if row.PhotoUID != center {
			member = row.PhotoUID
			break
		}
	}
	require.NotEmpty(t, member)
	for _, uid := range []string{center, member} {
		require.NoError(t, Db().Create(&entity.SimilarityStackMember{PhotoUID: uid, CenterUID: center}).Error)
	}
	t.Cleanup(func() {
		require.NoError(t, Db().Where("center_uid = ?", center).Delete(&entity.SimilarityStackMember{}).Error)
	})
	rows, _, err = Photos(form.SearchPhotos{UID: center, Stack: true})
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	require.Equal(t, center, rows[0].PhotoUID)
}
