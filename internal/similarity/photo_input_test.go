package similarity

import (
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/stretchr/testify/require"
)

func TestPhotoInputCacheRevalidation(t *testing.T) {
	conf := config.NewIsolatedTestConfig("preview-revision", t.TempDir(), true)
	photoprism.SetConfig(conf)
	c := &photoInputCache{root: conf.OriginalsPath(), version: "test-version", checks: make(map[photoInputKey]photoInputCheck), pending: make(map[photoInputKey]bool)}
	item := Item{Name: "sample.bmp", Hash: "hash"}
	key := photoInputKey{item.Name, item.Hash}
	original := filepath.Join(c.root, item.Name)
	require.NoError(t, os.WriteFile(original, []byte("BM synthetic test input"), 0600))
	preview := original + ".jpg"
	f, err := os.Create(preview)
	require.NoError(t, err)
	require.NoError(t, jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil))
	require.NoError(t, f.Close())
	oldInfo, err := os.Stat(preview)
	require.NoError(t, err)
	expected := photoPreviewRevision(c.version+item.Hash, oldInfo)
	rev, pending := c.revision(item, "image/bmp", false)
	require.Empty(t, rev)
	require.True(t, pending)
	require.Eventually(t, func() bool { rev, pending := c.revision(item, "image/bmp", false); return rev == expected && !pending }, 5*time.Second, 5*time.Millisecond)
	// A warm catalog pass must use the validated metadata without stat'ing the preview.
	later := oldInfo.ModTime().Add(time.Hour)
	require.NoError(t, os.Chtimes(preview, later, later))
	rev, pending = c.revision(item, "image/bmp", false)
	require.False(t, pending)
	require.Equal(t, expected, rev)
	require.False(t, c.confirm(item, "image/bmp", expected))
	rev, pending = c.revision(item, "image/bmp", false)
	require.False(t, pending)
	require.NotEqual(t, expected, rev)
	require.True(t, c.confirm(item, "image/bmp", rev))
	current := rev
	// Persist and restore only live validation; no original or preview read is needed.
	c.path = filepath.Join(t.TempDir(), "private-cache", "inputs.gob")
	c.snapshot()
	st, err := os.Stat(c.path)
	require.NoError(t, err)
	require.Zero(t, st.Mode().Perm()&0077)
	restored := &photoInputCache{root: c.root, version: c.version, path: c.path, checks: make(map[photoInputKey]photoInputCheck), pending: make(map[photoInputKey]bool)}
	restored.restore()
	restored.path = ""
	rev, pending = restored.revision(item, "image/bmp", false)
	require.False(t, pending)
	require.Equal(t, current, rev)
	require.NoError(t, os.Remove(preview))
	require.False(t, restored.confirm(item, "image/bmp", current))
	rev, pending = restored.revision(item, "image/bmp", false)
	require.False(t, pending)
	require.Equal(t, inputRevision(c.version+item.Hash, "", ""), rev)
	// An expired validation marks the row as pending and rechecks it in the background.
	restored.remember(key, photoInputCheck{current, time.Now().Add(-2 * time.Hour)})
	rev, pending = restored.revision(item, "image/bmp", false)
	require.False(t, pending)
	require.Equal(t, inputRevision(c.version+item.Hash, "", ""), rev, "an older observation must not overwrite a fresh one")
	restored.mu.Lock()
	restored.checks[key] = photoInputCheck{current, time.Now().Add(-photoInputTTL - time.Second)}
	restored.mu.Unlock()
	rev, pending = restored.revision(item, "image/bmp", false)
	require.Empty(t, rev)
	require.True(t, pending)
	require.Eventually(t, func() bool {
		rev, pending := restored.revision(item, "image/bmp", false)
		return rev == inputRevision(c.version+item.Hash, "", "") && !pending
	}, 5*time.Second, 5*time.Millisecond)
}

func TestPhotoInputSnapshotScope(t *testing.T) {
	conf := config.NewIsolatedTestConfig("scope-preview", t.TempDir(), true)
	first := preparePhotoInputs(conf, "v1")
	require.Same(t, first, preparePhotoInputs(conf, "v1"))
	require.NotSame(t, first, preparePhotoInputs(conf, "v2"))
	other := config.NewIsolatedTestConfig("other-preview", t.TempDir(), true)
	require.NotSame(t, first, preparePhotoInputs(other, "v1"))
	require.False(t, (photoInputCheck{"", time.Now().Add(-photoInputRetry - time.Second)}).valid(time.Now()))
	require.False(t, (photoInputCheck{"revision", time.Now().Add(time.Hour)}).valid(time.Now()))
}
