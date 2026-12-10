package similarity

import (
	"os"
	"sync"
	"time"

	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/photoprism/photoprism/pkg/fs"
)

// All visual photo extractors use the same input revision. Resolve historical
// sidecar paths once across algorithms. A query never calls an extractor.
type photoInputKey struct{ root, name, hash string }
type photoInputPath struct {
	original, visual string
	checked          time.Time
}

var photoInputs = struct {
	sync.Mutex
	paths       map[photoInputKey]photoInputPath
	pending     map[photoInputKey]bool
	queue       chan photoInputKey
	once        sync.Once
	lastCleanup time.Time
}{paths: make(map[photoInputKey]photoInputPath), pending: make(map[photoInputKey]bool), queue: make(chan photoInputKey, 4096)}

func resolvePhotoInput(key photoInputKey) photoInputPath {
	p := photoInputPath{checked: time.Now()}
	filename, err := fs.SafeJoin(key.root, key.name)
	if err != nil {
		return p
	}
	mf, err := photoprism.NewMediaFile(filename)
	if err != nil {
		return p
	}
	if _, err = os.Stat(filename); err != nil {
		return p
	}
	p.original, p.visual = filename, filename
	if preview, err := mf.PreviewImage(); err == nil {
		p.visual = preview.FileName()
	}
	return p
}

func rememberPhotoInput(key photoInputKey, p photoInputPath) {
	photoInputs.Lock()
	defer photoInputs.Unlock()
	if time.Since(photoInputs.lastCleanup) > 30*time.Minute {
		for k, v := range photoInputs.paths {
			if p.checked.Sub(v.checked) > time.Hour {
				delete(photoInputs.paths, k)
			}
		}
		photoInputs.lastCleanup = p.checked
	}
	if existing := photoInputs.paths[key]; !existing.checked.After(p.checked) {
		photoInputs.paths[key] = p
	}
}

func runPhotoInputChecks() {
	for range 4 {
		go func() {
			for key := range photoInputs.queue {
				p := resolvePhotoInput(key)
				rememberPhotoInput(key, p)
				photoInputs.Lock()
				delete(photoInputs.pending, key)
				photoInputs.Unlock()
			}
		}()
	}
}

func photoInputRevision(root, version string, item Item, mime string, fresh bool) (string, bool) {
	key := version + item.Hash
	if mime == "image/jpeg" && fs.FileType(item.Name) == fs.ImageJpeg {
		return inputRevision(key, "", ""), false
	}
	lookup := photoInputKey{root, item.Name, item.Hash}
	var p photoInputPath
	if fresh {
		p = resolvePhotoInput(lookup)
	} else {
		photoInputs.once.Do(runPhotoInputChecks)
		photoInputs.Lock()
		p = photoInputs.paths[lookup]
		// Refresh the selected path periodically, including newly generated previews.
		if p.checked.IsZero() || time.Since(p.checked) > 30*time.Minute {
			if !photoInputs.pending[lookup] {
				select {
				case photoInputs.queue <- lookup:
					photoInputs.pending[lookup] = true
				default:
				}
			}
			photoInputs.Unlock()
			return "", true
		}
		photoInputs.Unlock()
	}
	if p.original == "" {
		return "", false
	}
	if p.original == p.visual {
		return inputRevision(key, "", ""), false
	}
	// Recheck size and modification time rather than retaining a previous score
	// when an external preview is replaced.
	st, err := os.Stat(p.visual)
	if err != nil {
		return "", false
	}
	return photoPreviewRevision(key, st), false
}
