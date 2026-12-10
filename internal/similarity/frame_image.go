package similarity

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

var rendering = make(chan struct{}, 1)

const frameChunk = 32

func sampleTime(dir string, index int) (float64, error) {
	file, err := os.Open(filepath.Join(dir, "times"))
	if err != nil {
		return 0, err
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		var n int
		var pts, num, den int64
		if _, err := fmt.Sscanf(strings.TrimSpace(lines.Text()), "%d %d %d/%d", &n, &pts, &num, &den); err == nil && n == index && den > 0 {
			return float64(pts) * float64(num) / float64(den), nil
		}
	}
	return 0, errors.New("sample timestamp unavailable")
}

func renderChunk(ctx context.Context, bin, file, dir string, start int) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dir), "frames-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Keep the scanner's fps filter before selecting samples, including on VFR sources.
	filter := fmt.Sprintf("fps=1,scale=512:512:force_original_aspect_ratio=decrease,select='between(n,%d,%d)'", start, start+frameChunk-1)
	cmd := exec.CommandContext(ctx, bin, "-nostdin", "-loglevel", "error", "-i", file, "-map", "0:V:0", "-vf", filter, "-frames:v", strconv.Itoa(frameChunk), "-fps_mode", "passthrough", "-stats_mux_pre", filepath.Join(tmp, "times"), "-stats_mux_pre_fmt", "{n} {ptsi} {tbi}", "-start_number", strconv.Itoa(start), filepath.Join(tmp, "%08d.jpg"))
	if err := cmd.Run(); err != nil {
		return err
	}
	return os.Rename(tmp, dir)
}

func FrameImage(ctx context.Context, conf *config.Config, s *entity.Session, uid, hash string, index int) (string, float64, error) {
	if index < 0 || index > 2147483600 {
		return "", 0, ErrPairSource
	}
	item, err := visibleFile(conf.Db().WithContext(ctx), s, uid)
	if err != nil || item.Kind != "video" || item.Hash != hash {
		return "", 0, ErrPairSource
	}
	path, err := fs.SafeJoin(conf.OriginalsPath(), item.Name)
	if err != nil {
		return "", 0, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	start := index - index%frameChunk
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("review-v1/%s/%s/%d/%d/%d", uid, hash, st.ModTime().UnixNano(), st.Size(), start))))
	base := filepath.Join(conf.CachePath(), "similarity", "review", key[:2])
	dir := filepath.Join(base, key)
	if _, err = os.Stat(dir); os.IsNotExist(err) {
		select {
		case rendering <- struct{}{}:
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
		defer func() { <-rendering }()
		if _, err = os.Stat(dir); os.IsNotExist(err) {
			if err = os.MkdirAll(base, 0700); err != nil {
				return "", 0, err
			}
			if err = renderChunk(ctx, conf.FFmpegBin(), path, dir, start); err != nil {
				return "", 0, err
			}
		}
	}
	image := filepath.Join(dir, fmt.Sprintf("%08d.jpg", index))
	if _, err = os.Stat(image); err != nil {
		return "", 0, ErrPairSource
	}
	t, err := sampleTime(dir, index-start)
	return image, t, err
}
