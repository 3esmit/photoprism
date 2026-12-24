package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/ffmpeg"
	"github.com/photoprism/photoprism/internal/ffmpeg/encode"
	"github.com/photoprism/photoprism/internal/thumb"
	"github.com/photoprism/photoprism/pkg/fs"
	"github.com/photoprism/photoprism/pkg/media"
	"github.com/photoprism/photoprism/pkg/rnd"
)

// Bound concurrent decodes on cache misses. A video decoder needs the full
// budget and serializing extraction also coalesces requests for the same frame.
const thumbSlots int64 = 2

var thumbRenders = semaphore.NewWeighted(thumbSlots)

func withThumbSlot(ctx context.Context, weight int64, render func() (string, error)) (string, error) {
	if err := thumbRenders.Acquire(ctx, weight); err != nil {
		return "", err
	}
	defer thumbRenders.Release(weight)

	return render()
}

// Motion photos may have FileVideo set even though the file is an image.
func isThumbVideo(fileName string, f *entity.File) bool {
	kind := media.FromName(fileName)
	return kind != media.Image && (kind == media.Video || media.Video.Equal(f.MediaType) || f.FileVideo)
}

// renderThumb supplies only still images to the image loader. A primary file
// can itself be a video when the index contains no separate preview.
func renderThumb(ctx context.Context, conf *config.Config, fileName string, f *entity.File, render func(string, int) (string, error)) (string, error) {
	kind := media.FromName(fileName)
	if kind == media.Audio || media.Audio.Equal(f.MediaType) {
		return "", thumb.ErrNotCached
	}

	if !isThumbVideo(fileName, f) {
		return withThumbSlot(ctx, 1, func() (string, error) {
			return render(fileName, f.FileOrientation)
		})
	}

	return withThumbSlot(ctx, thumbSlots, func() (string, error) {
		frame, err := videoThumbFrame(ctx, conf, fileName, f)
		if err != nil {
			return "", err
		}
		return render(frame, thumb.OrientationNormal)
	})
}

// videoThumbFrame publishes a complete JPEG keyed by the video hash, never
// by the base name, which can also belong to an unrelated photo.
func videoThumbFrame(ctx context.Context, conf *config.Config, fileName string, f *entity.File) (string, error) {
	if !rnd.IsSHA1(f.FileHash) || !conf.FFmpegEnabled() || conf.FFmpegExclude().Contains(f.FileCodec, f.FileType, fs.FileType(fileName).String()) {
		return "", thumb.ErrNotCached
	}

	dir := conf.MediaFileCachePath(f.FileHash)
	name := filepath.Join(dir, f.FileHash+"_frame.jpg")
	if fs.FileExistsNotEmpty(name) {
		return name, nil
	}

	tmp, err := os.CreateTemp(dir, ".frame-*.jpg")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Close(); err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Decode near the start, independent of duration, even for long movies.
	opt := encode.NewPreviewImageOptions(conf.FFmpegBin(), 0)
	cmd := ffmpeg.PreviewJpegCmd(ctx, fileName, tmp.Name(), opt)
	if err = cmd.Run(); ctx.Err() != nil {
		return "", ctx.Err()
	} else if err != nil {
		return "", err
	}

	if info, e := thumb.FileInfo(tmp.Name()); e != nil || info.Width <= 0 || info.Height <= 0 {
		return "", errors.New("invalid video preview frame")
	}
	if err = os.Rename(tmp.Name(), name); err != nil {
		return "", err
	}
	return name, nil
}
