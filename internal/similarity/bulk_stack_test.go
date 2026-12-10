package similarity

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
)

func TestStackAllPagesAndExactSHA1(t *testing.T) {
	conf := config.NewIsolatedTestConfig("bulk-stacks", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	// Each distinct content appears twice. Thirty groups span more than one page.
	for i := 0; i < 60; i++ {
		photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{PhotoUID: photo.PhotoUID, PhotoID: photo.ID, FileUID: rnd.GenerateUID('f'), FileName: fmt.Sprintf("%d.jpg", i), FileHash: fmt.Sprintf("%040x", i/2+1), FileRoot: entity.RootOriginals, MediaType: entity.MediaImage}
		require.NoError(t, db.Create(&file).Error)
	}
	f := Filter{Minimum: map[string]float64{"sha1": 50}, Maximum: map[string]float64{"sha1": 90}, Quorum: 1, Count: 5, Offset: 5}
	page, err := Groups(db, nil, f)
	require.NoError(t, err)
	require.Equal(t, 30, page.Total)
	require.Len(t, page.Groups, 5)
	result, err := StackAllGroups(context.Background(), db, nil, f, 1)
	require.NoError(t, err)
	require.Equal(t, 30, result.Groups)
	require.Equal(t, 60, result.Added)
	var count int64
	require.NoError(t, db.Model(&entity.SimilarityStackMember{}).Count(&count).Error)
	require.EqualValues(t, 60, count)
	retry, err := StackAllGroups(context.Background(), db, nil, f, 1)
	require.NoError(t, err)
	require.Zero(t, retry.Groups)
}

func TestStackAllPairsPreservesDirectEvidence(t *testing.T) {
	conf := config.NewIsolatedTestConfig("bulk-pairs", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	// A matches B and B matches C at this radius, while A does not match C.
	codes := []string{"0000000000000000", "0000000000000001", "0000000000000003"}
	for i, code := range codes {
		photo := entity.Photo{PhotoUID: fmt.Sprintf("p%015d", i), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{PhotoUID: photo.PhotoUID, PhotoID: photo.ID, FileUID: fmt.Sprintf("f%015d", i), FileName: fmt.Sprintf("%d.jpg", i), FileHash: fmt.Sprintf("%040x", i+1), FileRoot: entity.RootOriginals, MediaType: entity.MediaImage}
		require.NoError(t, db.Create(&file).Error)
		rev := inputRevision(fingerprintVersion()+file.FileHash, "", "")
		require.NoError(t, db.Create(&entity.SimilarityPrint{Algorithm: "dhash", FileUID: file.FileUID, Revision: rev, Data: []byte(fmt.Sprintf(`[["0",["%s"]]]`, code))}).Error)
	}
	q := PairQuery{Minimum: 98, Count: 1, Stack: "unstacked"}
	result, err := StackAllPairs(context.Background(), conf, nil, q)
	require.NoError(t, err)
	require.Equal(t, 1, result.Groups)
	require.Equal(t, 2, result.Added)
	var members []entity.SimilarityStackMember
	require.NoError(t, db.Order("photo_uid").Find(&members).Error)
	require.Len(t, members, 2)
	require.Equal(t, "p000000000000000", members[0].PhotoUID)
	require.Equal(t, "p000000000000001", members[1].PhotoUID)
	second, err := StackAllPairs(context.Background(), conf, nil, q)
	require.NoError(t, err)
	require.Equal(t, 1, second.Groups)
	require.Equal(t, 1, second.Added)
}
