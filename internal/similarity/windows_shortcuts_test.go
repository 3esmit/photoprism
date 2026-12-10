package similarity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
)

func TestWindowsShortcutCopies(t *testing.T) {
	conf := config.NewIsolatedTestConfig("windows-shortcuts", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	hash := strings.Repeat("a", 40)
	photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage}
	require.NoError(t, db.Create(&photo).Error)
	original := entity.File{PhotoUID: photo.PhotoUID, PhotoID: photo.ID, FileUID: rnd.GenerateUID('f'),
		FileName: "original.jpg", FileHash: hash, FileRoot: entity.RootOriginals, MediaType: entity.MediaImage}
	require.NoError(t, db.Create(&original).Error)
	alias := entity.Duplicate{FileName: "copy.jpg", FileRoot: entity.RootOriginals, FileHash: hash, FileSize: 100}
	require.NoError(t, db.Create(&alias).Error)
	items, err := ShortcutCopies(db, hash)
	require.NoError(t, err)
	require.Equal(t, []ShortcutCopy{{Original: "original.jpg", Copy: "copy.jpg", Hash: hash, Bytes: 100}}, items)
	valid, err := CurrentShortcutCopies(db, items)
	require.NoError(t, err)
	require.Equal(t, []bool{true}, valid)
	filter := Filter{Minimum: map[string]float64{"sha1": 100}, Quorum: 1}
	before, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Equal(t, 1, before.Total)
	becameIndexed := entity.File{PhotoUID: photo.PhotoUID, PhotoID: photo.ID, FileUID: rnd.GenerateUID('f'),
		FileName: alias.FileName, FileHash: hash, FileRoot: entity.RootOriginals, MediaType: entity.MediaImage}
	require.NoError(t, db.Create(&becameIndexed).Error)
	valid, err = CurrentShortcutCopies(db, items)
	require.NoError(t, err)
	require.Equal(t, []bool{false}, valid)
	require.NoError(t, db.Unscoped().Delete(&becameIndexed).Error)
	require.NoError(t, db.Delete(&alias).Error)
	after, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Zero(t, after.Total)
	require.NoError(t, db.First(&entity.File{}, original.ID).Error)
}
