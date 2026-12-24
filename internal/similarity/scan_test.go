package similarity

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/photoprism/photoprism/pkg/fs"
	"github.com/photoprism/photoprism/pkg/rnd"
)

func TestScanScopes(t *testing.T) {
	require.Len(t, Catalog, 70)
	seen := map[string]bool{}
	stage := 0
	for _, algorithm := range Catalog {
		require.False(t, seen[algorithm.ID], algorithm.ID)
		seen[algorithm.ID] = true
		next := 0
		switch algorithm.Kind {
		case "audio":
			next = 1
		case "video":
			next = 2
		case "photo-in-video":
			next = 3
		}
		require.GreaterOrEqual(t, next, stage, algorithm.ID)
		stage = next
	}
	photo, ok := Find("ahash")
	require.True(t, ok)
	require.True(t, photo.accepts("photo", "photo"))
	require.False(t, photo.accepts("video", "video"))
	mixed, ok := Find("ahash-photo-in-video")
	require.True(t, ok)
	require.Equal(t, photo.ID, mixed.extractor())
	require.True(t, mixed.accepts("photo", "video"))
	require.True(t, mixed.accepts("video", "photo"))
	require.False(t, mixed.accepts("video", "video"))
	require.False(t, mixed.accepts("photo", "photo"))
	video, ok := Find("phash-video")
	require.True(t, ok)
	require.Equal(t, video.ID, video.extractor())
	require.Equal(t, "photo-in-video", Catalog[len(Catalog)-1].Kind)
}

// TestScanLifecycle covers publication, cache reuse, grouping, saved stacks and cancellation.
func TestScanLifecycle(t *testing.T) {
	conf := config.NewIsolatedTestConfig("similarity", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { require.NoError(t, conf.CloseDb()) })
	db := conf.Db()
	require.NoError(t, os.MkdirAll(conf.OriginalsPath(), fs.ModeDir))
	for range 2 {
		uid := rnd.GenerateUID('p')
		name := uid + ".mp3"
		path := filepath.Join(conf.OriginalsPath(), name)
		require.NoError(t, os.WriteFile(path, []byte("Original recording for similarity tests"), fs.ModeFile))
		photo := entity.Photo{PhotoUID: uid, PhotoName: uid, PhotoType: entity.MediaAudio}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{PhotoID: photo.ID, PhotoUID: uid, FileUID: rnd.GenerateUID('f'), FileName: name, FileHash: fs.Hash(path), FileRoot: entity.RootOriginals, MediaType: entity.MediaAudio, FilePrimary: true}
		require.NoError(t, db.Create(&file).Error)
		t.Cleanup(func() { db.Unscoped().Delete(&file); db.Unscoped().Delete(&photo) })
	}
	id, ok := Find("lzjd-audio")
	require.True(t, ok)
	require.Error(t, Start(conf, "missing", -1, false))
	status := &task{}
	require.NoError(t, scan(context.Background(), conf, id, 95, false, status))
	require.Zero(t, status.Failed)
	require.GreaterOrEqual(t, status.Processed, 2)
	var initial entity.SimilarityScan
	require.NoError(t, db.First(&initial, "algorithm = ?", id.ID).Error)
	require.NotEmpty(t, initial.Generation)
	require.NoError(t, scan(context.Background(), conf, id, 95, false, &task{}))
	var latest entity.SimilarityScan
	require.NoError(t, db.First(&latest, "algorithm = ?", id.ID).Error)
	require.Equal(t, initial.Generation, latest.Generation)
	require.NoError(t, scan(context.Background(), conf, id, 99, false, &task{}))
	require.NoError(t, db.First(&latest, "algorithm = ?", id.ID).Error)
	require.Equal(t, initial.Generation, latest.Generation)
	require.Equal(t, initial.Minimum, latest.Minimum)
	filter := Filter{Minimum: map[string]float64{"sha1": 100, "lzjd-audio": 95}, Quorum: 2, Kind: "audio"}
	result, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Empty(t, result.Pending)
	require.Len(t, result.Groups, 1)
	group := result.Groups[0]
	require.Len(t, group.Members, 1)
	require.Len(t, group.Members[0].Evidence, 2)
	require.Error(t, Apply(db, nil, filter, []string{"stale"}))
	require.Error(t, Apply(db, nil, filter, []string{group.Version}, map[string]string{group.Version: "invalid"}))
	preferred := map[string]string{group.Version: group.Members[0].UID}
	require.NoError(t, Apply(db, nil, filter, []string{group.Version}, preferred))
	require.NoError(t, Apply(db, nil, filter, []string{group.Version}, preferred))
	saved, err := Saved(db, nil)
	require.NoError(t, err)
	require.Len(t, saved, 1)
	require.Equal(t, group.Members[0].UID, saved[0].Center.UID)
	require.NoError(t, Undo(db, nil, saved[0].Center.UID))
	require.Error(t, Undo(db, nil, saved[0].Center.UID))
	filter.Minimum["lzjd-audio"] = 90
	result, err = Groups(db, nil, filter)
	require.NoError(t, err)
	require.Contains(t, result.Pending, "lzjd-audio")
	require.Error(t, Apply(db, nil, filter, []string{group.Version}))
	slots <- struct{}{}
	require.NoError(t, Start(conf, "lzjd-audio", 90, true))
	require.Error(t, Start(conf, "lzjd-audio", 90, true))
	Cancel("lzjd-audio")
	<-slots
	require.Eventually(t, func() bool { return Progress()["lzjd-audio"].State == "cancelled" }, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, Start(conf, "sha1", 50, true))
	require.Eventually(t, func() bool { return Progress()["sha1"].State == "complete" }, 3*time.Second, 10*time.Millisecond)
	var exact entity.SimilarityScan
	require.NoError(t, db.First(&exact, "algorithm = ?", "sha1").Error)
	require.Equal(t, float64(100), exact.Minimum)
	RunIncremental(context.Background(), conf)
}

func TestPreferredPhoto(t *testing.T) {
	center := Item{UID: "center", Kind: "photo", Width: 800, Height: 600, Size: 300000}
	g := Group{Center: center, Members: []Member{
		{Item: Item{UID: "larger", Kind: "photo", Width: 1600, Height: 1200, Size: 100000}},
		{Item: Item{UID: "quality", Kind: "photo", Width: 1600, Height: 1200, Size: 200000}},
		{Item: Item{UID: "copy", Kind: "photo", Width: 2000, Height: 2000, Size: 900000, Copy: true}},
	}}
	require.Equal(t, "quality", preferredPhoto(g))
}

// TestRank checks vote ordering, media filters, quorum and direct center membership.
func TestRank(t *testing.T) {
	items := map[string]Item{}
	for _, uid := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		items[uid] = Item{UID: uid, Kind: "photo"}
	}
	items["d"] = Item{UID: "d", Kind: "video"}
	votes := map[pair]map[string]Evidence{
		{"a", "b"}: {"ahash": {Algorithm: "ahash", Score: 99}},
		{"a", "c"}: {"ahash": {Algorithm: "ahash", Score: 97}},
		{"a", "d"}: {"ahash": {Algorithm: "ahash", Score: 98}},
		{"e", "f"}: {"pdq": {Algorithm: "pdq", Score: 92}, "phash": {Algorithm: "phash", Score: 90}},
		{"f", "g"}: {"pdq": {Algorithm: "pdq", Score: 90}},
	}
	f := Filter{Minimum: map[string]float64{"ahash": 90, "phash": 90, "pdq": 90}, Kind: "all", Quorum: 1}
	require.NoError(t, f.Validate())
	ranked := rank(items, votes, f, nil)
	require.Equal(t, "f", ranked[0].Center.UID)
	require.Equal(t, "e", ranked[0].Members[0].UID)
	f.Kind = "photo"
	f.Order = "count"
	ranked = rank(items, votes, f, nil)
	for _, g := range ranked {
		for _, m := range g.Members {
			require.Equal(t, "photo", m.Kind)
		}
	}
	f.Kind = "all"
	require.Equal(t, "a", rank(items, votes, f, nil)[0].Center.UID)
	f.Quorum = 2
	require.Len(t, rank(items, votes, f, nil), 1)
	f.Minimum["other"] = 100
	require.Error(t, f.Validate())
}

// TestMirrorScan verifies the worker protocol, evidence publication and library review with real PDQ hashes.
func TestMirrorScan(t *testing.T) {
	if os.Getenv("PHOTOPRISM_TEST_SIMILARITY") != "1" {
		t.Skip("requires installed similarity runtime")
	}
	conf := config.NewIsolatedTestConfig("mirror", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	photoprism.SetConfig(conf)
	t.Cleanup(func() { require.NoError(t, conf.CloseDb()) })
	db := conf.Db()
	path := filepath.Join(conf.OriginalsPath(), "original.jpg")
	reflected := filepath.Join(conf.OriginalsPath(), "mirror.jpg")
	require.NoError(t, fs.Copy("../photoprism/testdata/flash.jpg", path, false))
	out, err := exec.Command(conf.FFmpegBin(), "-nostdin", "-v", "error", "-i", path, "-vf", "hflip", "-q:v", "2", reflected).CombinedOutput()
	require.NoError(t, err, string(out))
	for i, name := range []string{path, reflected} {
		uid := fmt.Sprintf("ps6sg6be2lvl0yh%d", i)
		photo := entity.Photo{PhotoUID: uid, PhotoName: uid, PhotoType: entity.MediaImage}
		require.NoError(t, db.Create(&photo).Error)
		file := entity.File{PhotoID: photo.ID, PhotoUID: uid, FileUID: fmt.Sprintf("fs6sg6be2lvl0yh%d", i), FileName: filepath.Base(name), FileHash: fs.Hash(name), FileRoot: entity.RootOriginals, MediaType: entity.MediaImage, FilePrimary: true}
		require.NoError(t, db.Create(&file).Error)
		t.Cleanup(func() { db.Unscoped().Delete(&file); db.Unscoped().Delete(&photo) })
	}
	alg, ok := Find("pdq")
	require.True(t, ok)
	progress := &task{}
	require.NoError(t, scan(context.Background(), conf, alg, 88, false, progress))
	require.Zero(t, progress.Failed, progress.Error)
	result, err := Groups(db, nil, Filter{Minimum: map[string]float64{"pdq": 88, "sha1": 100}, Kind: "photo", Quorum: 1})
	require.NoError(t, err)
	require.Len(t, result.Groups, 1)
	evidence := result.Groups[0].Members[0].Evidence
	require.Len(t, evidence, 1)
	require.Equal(t, "pdq", evidence[0].Algorithm)
	require.Contains(t, evidence[0].Detail, "reflect")
	var baseline entity.SimilarityMatch
	require.NoError(t, db.First(&baseline, "algorithm = ?", "pdq").Error)
	progress = &task{}
	require.NoError(t, scan(context.Background(), conf, alg, 87, false, progress))
	require.Equal(t, 1, progress.Reused)
	var widened entity.SimilarityMatch
	require.NoError(t, db.First(&widened, "algorithm = ?", "pdq").Error)
	require.NotEqual(t, baseline.Generation, widened.Generation)
	widened.Generation = baseline.Generation
	require.Equal(t, baseline, widened)

	// An older or stale score must be computed again, even with identical file UIDs.
	for _, inputs := range []string{"", pairInputs("changed", "signature")} {
		require.NoError(t, db.Model(&entity.SimilarityMatch{}).Where("algorithm = ?", "pdq").UpdateColumn("inputs", inputs).Error)
		require.NoError(t, db.Model(&entity.SimilarityScan{}).Where("algorithm = ?", "pdq").UpdateColumn("manifest", "").Error)
		var setting entity.SimilarityScan
		require.NoError(t, db.First(&setting, "algorithm = ?", "pdq").Error)
		progress = &task{}
		require.NoError(t, scan(context.Background(), conf, alg, setting.Minimum-1, false, progress))
		require.Zero(t, progress.Reused)
		var fresh entity.SimilarityMatch
		require.NoError(t, db.First(&fresh, "algorithm = ?", "pdq").Error)
		require.Equal(t, baseline.Inputs, fresh.Inputs)
		require.Equal(t, baseline.Score, fresh.Score)
	}
}
