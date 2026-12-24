package similarity

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPhotoCatalogCacheScopeAndRevisions(t *testing.T) {
	conf := config.NewIsolatedTestConfig("photo-catalog-cache", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	ctx := context.Background()
	admin := entity.SessionFixtures.Pointer("alice")
	guest := (&entity.Session{}).SetUser(entity.UserFixtures.Pointer("guest"))
	var uids []string
	for i := 1; i <= 3; i++ {
		photo := entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: entity.MediaImage, PhotoPrivate: true}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{PhotoUID: photo.PhotoUID, PhotoID: photo.ID, FileUID: rnd.GenerateUID('f'), FileName: fmt.Sprintf("sample-%d.jpg", i), FileHash: fmt.Sprintf("%040x", i), FileMime: "image/jpeg", FileRoot: entity.RootOriginals, MediaType: entity.MediaImage}
		require.NoError(t, db.Create(&file).Error)
		uids = append(uids, file.FileUID)
		rev := inputRevision(fingerprintVersion()+file.FileHash, "", "")
		require.NoError(t, db.Create(&entity.SimilarityPrint{Algorithm: "dhash", FileUID: file.FileUID, Revision: rev, Data: []byte(`[["0",["0000000000000000"]]]`)}).Error)
	}
	epoch, tracked := "one", true
	cache := photoCatalogCache{epoch: func(_ *gorm.DB, prints bool, ids ...string) (string, bool) {
		require.True(t, prints)
		require.Equal(t, []string{"dhash"}, ids)
		return epoch, tracked
	}}
	q := PhotoPairQuery{Quorum: 1, Count: 1, Stack: "unstacked"}
	f, err := q.filter()
	require.NoError(t, err)
	read := func(s *entity.Session) (*photoSelection, *photoCatalogEntry) {
		sel, pending, err := cache.read(db.WithContext(ctx), conf, s, q, f)
		require.NoError(t, err)
		return sel, pending
	}
	first, pending := read(admin)
	require.NotNil(t, pending)
	require.Equal(t, 3, first.coverage["dhash"].Indexed)
	epoch = "two"
	cache.publish(db, pending)
	require.Nil(t, cache.entry)
	first, pending = read(admin)
	cache.publish(db, pending)
	require.Same(t, pending, cache.entry)
	page, pos, more, err := first.catalog.page(ctx, "", photoMatchPosition{}, 1)
	require.NoError(t, err)
	require.True(t, more)
	require.Len(t, page, 1)
	next, pending := read(admin)
	require.Nil(t, pending)
	require.Same(t, first.catalog.shared, next.catalog.shared)
	hits, _, _, err := next.catalog.page(ctx, "", pos, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.NotEqual(t, page[0], hits[0])
	q.FileUID = uids[0]
	source, pending := read(admin)
	require.Nil(t, pending)
	require.True(t, source.sourceReady)
	require.Same(t, first.catalog.shared, source.catalog.shared)
	q.FileUID = ""
	private, pending := read(guest)
	require.Nil(t, pending)
	require.Nil(t, private.catalog.shared)
	require.Empty(t, private.catalog.files)

	pair := findingPairKey(page[0].Left, page[0].Right)
	require.NoError(t, db.Create(&entity.SimilarityReviewDecision{Owner: reviewOwner(admin), LeftUID: pair.left, RightUID: pair.right}).Error)
	updated, pending := read(admin)
	require.Nil(t, pending)
	require.True(t, updated.catalog.excluded[pair])
	require.False(t, first.catalog.excluded[pair])
	require.NoError(t, db.Model(&entity.SimilarityPrint{}).Where("algorithm = ? AND file_uid = ?", "dhash", uids[0]).Update("revision", "obsolete").Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		fresh, err := loadPhotoSelection(ctx, tx, conf, admin, q, f, uids, true)
		require.NoError(t, err)
		require.Nil(t, fresh.catalog.shared)
		require.Equal(t, 2, fresh.coverage["dhash"].Indexed)
		return nil
	}))
	epoch = "three"
	reloaded, pending := read(admin)
	require.NotNil(t, pending)
	require.Equal(t, 2, reloaded.coverage["dhash"].Indexed)
	require.Equal(t, 1, reloaded.coverage["dhash"].Stale)
	tracked = false
	ordinary, pending := read(admin)
	require.Nil(t, pending)
	require.Nil(t, ordinary.catalog.shared)
	require.Equal(t, ordinary.coverage, reloaded.coverage)
}

func TestPhotoCatalogCacheVerificationAndIndex(t *testing.T) {
	ctx := context.Background()
	filter := Filter{Minimum: map[string]float64{"dhash": 100}, Quorum: 1}
	var files []photoMatchFile
	for i := range 256 {
		uid := fmt.Sprintf("%03d", i)
		files = append(files, binaryTestFile(uint(i), uid, uid, map[string]byte{"dhash": byte(i)}))
	}
	files[1].Prints = files[0].Prints
	files[0].Item.Name, files[0].Item.Hash = "preview.heic", "hash"
	key := photoInputKey{Name: "preview.heic", Hash: "hash"}
	inputs := &photoInputCache{pending: map[photoInputKey]bool{key: true}, checks: make(map[photoInputKey]photoInputCheck)}
	base, err := newPhotoMatchCatalog(files, nil, filter)
	require.NoError(t, err)
	entry := &photoCatalogEntry{base: &photoSelection{
		catalog: base, inputs: inputs, preview: map[string]bool{"000": true},
		revisions: map[string]string{"000": "revision"},
		coverage:  map[string]*PhotoCoverage{"dhash": {Eligible: 256, Indexed: 256}},
	}}
	_, err = entry.view(ctx, "absent", filter)
	require.ErrorIs(t, err, ErrPairSource)
	waiting, err := entry.view(ctx, "000", filter)
	require.NoError(t, err)
	require.False(t, waiting.sourceReady)
	require.Equal(t, 1, waiting.coverage["dhash"].Verifying)
	hits, _, _, err := waiting.catalog.page(ctx, "", photoMatchPosition{}, 1)
	require.NoError(t, err)
	require.Empty(t, hits)
	require.NotNil(t, waiting.catalog.index["dhash"])
	inputs.remember(key, photoInputCheck{Revision: "revision", Checked: time.Now()})
	active, err := entry.view(ctx, "000", filter)
	require.NoError(t, err)
	require.True(t, active.sourceReady)
	require.Equal(t, 256, active.coverage["dhash"].Indexed)
	hits, _, _, err = active.catalog.page(ctx, "000", photoMatchPosition{}, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Same(t, waiting.catalog.index["dhash"], active.catalog.index["dhash"])
	require.Nil(t, entry.blockIndex(ctx, "dhash", 98, false))
	require.NotSame(t, active.catalog.index["dhash"], entry.blockIndex(ctx, "dhash", 98, true))
	require.Empty(t, waiting.catalog.files[0].Prints)
	active.catalog.files[0].Prints = nil
	require.NotEmpty(t, base.files[0].Prints)
	inputs.remember(key, photoInputCheck{Checked: time.Now()})
	missing, err := entry.view(ctx, "000", filter)
	require.NoError(t, err)
	require.False(t, missing.sourceReady)
	require.Equal(t, 1, missing.coverage["dhash"].Stale)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = entry.view(canceled, "", filter)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, entry.catalogBytes(), photoCatalogBudget)
	name := strings.Repeat("x", photoCatalogBudget/len(files))
	for i := range files {
		files[i].Item.Name = name
	}
	require.Greater(t, entry.catalogBytes(), photoCatalogBudget)
}
