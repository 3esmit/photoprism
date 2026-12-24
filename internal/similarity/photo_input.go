package similarity

import (
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/photoprism/photoprism/pkg/fs"
)

const (
	photoInputTTL         = 30 * time.Minute
	photoInputRetry       = time.Minute
	photoInputSaveDelay   = 15 * time.Second
	photoInputSavePeriod  = 5 * time.Minute
	maxPhotoInputSnapshot = 32 << 20
)

type photoInputKey struct{ Name, Hash string }
type photoInputCheck struct {
	Revision string
	Checked  time.Time
}

type photoInputCache struct {
	root, version, path string
	mu                  sync.Mutex
	checks              map[photoInputKey]photoInputCheck
	pending             map[photoInputKey]bool
	queue               []photoInputKey
	workers             int
	saving              bool
	dirty               bool
	lastPruned          time.Time
	lastSave            time.Time
}

var photoInputCaches sync.Map

// One cache per extractor and input layout. Permissions remain in the caller's
// database query. This cache holds only the revision of an already indexed file.
func preparePhotoInputs(conf *config.Config, version string) *photoInputCache {
	root := conf.OriginalsPath()
	id := sha256.Sum256([]byte("visual-input-v1\x00" + root + "\x00" + conf.SidecarPath() + "\x00" + version))
	path := filepath.Join(conf.CachePath(), "similarity", fmt.Sprintf("photo-inputs-%x.gob", id))
	// Load a restart snapshot only once, without competing with background checks.
	get, _ := photoInputCaches.LoadOrStore(path, sync.OnceValue(func() *photoInputCache {
		c := &photoInputCache{root: root, version: version, path: path, checks: make(map[photoInputKey]photoInputCheck), pending: make(map[photoInputKey]bool)}
		c.restore()
		return c
	}))
	return get.(func() *photoInputCache)()
}

func (c *photoInputCache) restore() {
	f, err := os.Open(c.path)
	if err != nil {
		return
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > maxPhotoInputSnapshot {
		return
	}
	var saved map[photoInputKey]photoInputCheck
	if gob.NewDecoder(f).Decode(&saved) != nil {
		return
	}
	now := time.Now()
	for key, result := range saved {
		if result.Revision != "" && result.valid(now) {
			c.checks[key] = result
		}
	}
}

func (r photoInputCheck) valid(now time.Time) bool {
	ttl := photoInputTTL
	if r.Revision == "" {
		ttl = photoInputRetry
	}
	return !r.Checked.IsZero() && !r.Checked.After(now) && now.Sub(r.Checked) < ttl
}

// Coalesce hundreds of observations into a single atomic cache-file update.
// A partial write or an unwritable cache only costs a background recheck.
func (c *photoInputCache) snapshot() {
	c.mu.Lock()
	records := make(map[photoInputKey]photoInputCheck, min(len(c.checks), 100000))
	now := time.Now()
	budget := maxPhotoInputSnapshot - 1024
	for key, result := range c.checks {
		if result.Revision == "" || !result.valid(now) {
			continue
		}
		// Include space for gob's integer, length and timestamp fields.
		size := len(key.Name) + len(key.Hash) + len(result.Revision) + 96
		if size > budget || len(records) >= 100000 {
			break
		}
		records[key] = result
		budget -= size
	}
	c.dirty = false
	c.mu.Unlock()
	if os.MkdirAll(filepath.Dir(c.path), 0700) == nil {
		if f, err := os.CreateTemp(filepath.Dir(c.path), ".photo-inputs-*"); err == nil {
			name := f.Name()
			err = gob.NewEncoder(f).Encode(records)
			info, statErr := f.Stat()
			closeErr := f.Close()
			if err == nil && statErr == nil && info.Size() <= maxPhotoInputSnapshot && closeErr == nil {
				_ = os.Rename(name, c.path)
			}
			_ = os.Remove(name)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastSave = time.Now()
	if c.dirty {
		time.AfterFunc(photoInputSavePeriod, c.snapshot)
	} else {
		c.saving = false
	}
}

func (c *photoInputCache) remember(key photoInputKey, check photoInputCheck) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if current := c.checks[key]; current.Checked.After(check.Checked) {
		return
	}
	c.checks[key] = check
	if c.path != "" {
		c.dirty = true
		if !c.saving {
			c.saving = true
			delay := max(photoInputSaveDelay, time.Until(c.lastSave.Add(photoInputSavePeriod)))
			time.AfterFunc(delay, c.snapshot)
		}
	}
	if time.Since(c.lastPruned) > photoInputTTL {
		for k, v := range c.checks {
			if time.Since(v.Checked) > 2*photoInputTTL {
				delete(c.checks, k)
			}
		}
		c.lastPruned = time.Now()
	}
}

func (c *photoInputCache) inspect(key photoInputKey) photoInputCheck {
	check := photoInputCheck{Checked: time.Now()}
	original, err := fs.SafeJoin(c.root, key.Name)
	if err != nil {
		return check
	}
	mf, err := photoprism.NewMediaFile(original)
	if err != nil {
		return check
	}
	visual, err := mf.PreviewImage()
	if err != nil || visual.FileName() == original {
		check.Revision = inputRevision(c.version+key.Hash, "", "")
	} else if info, err := os.Stat(visual.FileName()); err == nil {
		check.Revision = photoPreviewRevision(c.version+key.Hash, info)
	}
	return check
}

// Drain every distinct queued original, even when the requesting page ends.
// A later synchronous check wins over an older background observation.
func (c *photoInputCache) drain() {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.workers--
			c.queue = nil
			c.mu.Unlock()
			return
		}
		key := c.queue[0]
		c.queue[0] = photoInputKey{}
		c.queue = c.queue[1:]
		c.mu.Unlock()
		c.remember(key, c.inspect(key))
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
	}
}

func (c *photoInputCache) revision(item Item, mime string, fresh bool) (string, bool) {
	if mime == "image/jpeg" && fs.FileType(item.Name) == fs.ImageJpeg {
		return inputRevision(c.version+item.Hash, "", ""), false
	}
	key := photoInputKey{item.Name, item.Hash}
	if fresh {
		result := c.inspect(key)
		c.remember(key, result)
		return result.Revision, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if result := c.checks[key]; result.valid(time.Now()) {
		return result.Revision, false
	}
	if !c.pending[key] {
		c.pending[key] = true
		c.queue = append(c.queue, key)
		if c.workers < 4 {
			c.workers++
			go c.drain()
		}
	}
	return "", true
}

// Always inspect the selected preview again before exposing a pair or stacking.
func (c *photoInputCache) confirm(item Item, mime, expected string) bool {
	if expected == "" {
		return false
	}
	current, _ := c.revision(item, mime, true)
	return current == expected
}
