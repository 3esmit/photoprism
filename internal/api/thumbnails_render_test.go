package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/photoprism/get"
	"github.com/photoprism/photoprism/internal/thumb"
	"github.com/photoprism/photoprism/pkg/fs"
)

func TestThumbFileMotionPhoto(t *testing.T) {
	f := &entity.File{FileVideo: true, MediaType: "live", FileOrientation: 6}
	for _, original := range []string{"motion.jpg", "motion.HEIC"} {
		name, err := renderThumb(t.Context(), get.Config(), original, f, func(src string, orientation int) (string, error) {
			require.Equal(t, 6, orientation)
			return src, nil
		})
		require.NoError(t, err)
		require.Equal(t, original, name)
	}
}

func TestThumbFileVideo(t *testing.T) {
	conf := get.Config()
	setTestCachePath(t)
	SetTestThumbUncached(t, true)
	src := fs.Abs("../ffmpeg/testdata/30fps.mov")
	f := &entity.File{
		FileVideo: true, FileType: "mov", FileHash: "2cad9168fa6acc5c5c2965ddf6ec465ca42fd818",
		FileWidth: 640, FileHeight: 360,
	}
	size := thumb.Sizes[thumb.Tile224]

	_, err := thumbFile(t.Context(), conf, false, src, f, size)
	require.ErrorIs(t, err, thumb.ErrNotCached)
	excluded := *f
	excluded.FileCodec = "magy"
	prev := conf.Options().FFmpegExclude
	conf.Options().FFmpegExclude = "magy"
	t.Cleanup(func() { conf.Options().FFmpegExclude = prev })
	_, err = thumbFile(t.Context(), conf, true, src, &excluded, size)
	require.ErrorIs(t, err, thumb.ErrNotCached)
	require.NoDirExists(t, conf.MediaCachePath())

	if !conf.FFmpegEnabled() {
		t.Skip("FFmpeg unavailable")
	}
	require.FileExists(t, src)
	name, err := thumbFile(t.Context(), conf, true, src, f, size)
	require.NoError(t, err)
	_, err = thumb.FileInfo(name)
	require.NoError(t, err)
	require.Len(t, cachedFiles(t, conf.MediaCachePath()), 1)

	// Another size reuses the frame without reopening the original movie.
	missing := filepath.Join(t.TempDir(), "missing.MOV")
	second, err := thumbFile(t.Context(), conf, true, missing, f, thumb.Sizes[thumb.Fit720])
	require.NoError(t, err)
	require.NotEqual(t, name, second)
	require.FileExists(t, second)
	cover, err := coverFile(t.Context(), conf, missing, &excluded)
	require.NoError(t, err)
	require.FileExists(t, cover)
	require.Len(t, cachedFiles(t, conf.MediaCachePath()), 1)

	// A cache hit needs no permit, and a cancelled miss must not open a decoder.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cached, err := thumbFile(ctx, conf, true, missing, f, size)
	require.NoError(t, err)
	require.Equal(t, name, cached)
	_, err = thumbFile(ctx, conf, true, missing, f, thumb.Sizes[thumb.Tile500])
	require.ErrorIs(t, err, context.Canceled)
}

func TestThumbFileInvalidMovie(t *testing.T) {
	conf := get.Config()
	setTestCachePath(t)
	src := filepath.Join(t.TempDir(), "invalid.MOV")
	require.NoError(t, os.WriteFile(src, []byte("invalid"), 0600))
	f := &entity.File{FileHash: "2cad9168fa6acc5c5c2965ddf6ec465ca42fd818"}
	_, err := thumbFile(t.Context(), conf, true, src, f, thumb.Sizes[thumb.Tile224])
	require.Error(t, err)
	require.Empty(t, cachedFiles(t, conf.CachePath()))
}
