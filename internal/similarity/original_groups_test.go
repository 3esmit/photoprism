package similarity

import (
	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestOriginalFileVotes(t *testing.T) {
	conf := config.NewIsolatedTestConfig("original-votes", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	var files []entity.File
	for _, names := range [][]string{{"cover.jpg", "alternate.jpg"}, {"other.png"}} {
		p := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&p).Error)
		for i, name := range names {
			f := entity.File{FileUID: rnd.GenerateUID('f'), PhotoID: p.ID, PhotoUID: p.PhotoUID, FileName: name, FileHash: name, FileRoot: entity.RootOriginals, MediaType: entity.MediaImage, FilePrimary: i == 0}
			require.NoError(t, db.Create(&f).Error)
			files = append(files, f)
		}
	}
	v := fingerprintVersion()
	for i, id := range []string{"dhash", "ahash"} {
		require.NoError(t, db.Create(&entity.SimilarityScan{Algorithm: id, Generation: id, Manifest: "ready", Minimum: 90}).Error)
		m := entity.SimilarityMatch{Algorithm: id, Generation: id, LeftUID: files[i].FileUID, LeftHash: files[i].FileHash, RightUID: files[2].FileUID, RightHash: files[2].FileHash, Score: 100,
			Inputs: pairInputs(inputRevision(v+files[i].FileHash, "", ""), inputRevision(v+files[2].FileHash, "", ""))}
		require.NoError(t, db.Create(&m).Error)
	}
	f := Filter{Minimum: map[string]float64{"dhash": 90, "ahash": 90}, Quorum: 2}
	result, err := Groups(db, nil, f)
	require.NoError(t, err)
	require.Empty(t, result.Groups)
	f.Minimum = map[string]float64{"ahash": 90}
	f.Quorum = 1
	result, err = Groups(db, nil, f)
	require.NoError(t, err)
	require.Len(t, result.Groups, 1)
	g := result.Groups[0]
	require.ElementsMatch(t, []string{files[1].FileUID, files[2].FileUID}, []string{g.Center.FileUID, g.Members[0].FileUID})
	require.NoError(t, db.Model(&entity.SimilarityMatch{}).Where("algorithm = ?", "ahash").Update("inputs", "old-preview").Error)
	result, err = Groups(db, nil, f)
	require.NoError(t, err)
	require.Empty(t, result.Groups)
	require.Contains(t, result.Partial, "ahash")
}
