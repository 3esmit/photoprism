package similarity

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/photoprism/photoprism/pkg/fs"
	"github.com/photoprism/photoprism/pkg/rnd"
)

//go:embed engine.py
var engine string

// Algorithm describes one independently runnable scan.
type Algorithm struct {
	ID, Kind string
	Minimum  float64
}

// Catalog lists the available extractors and their initial retrieval thresholds.
var Catalog = []Algorithm{
	{"sha1", "file", 100},
	{"pdq", "image", 88},
	{"ahash", "image", 90},
	{"dhash", "image", 90},
	{"dhash-v", "image", 90},
	{"phash", "image", 90},
	{"phash-simple", "image", 90},
	{"whash", "image", 90},
	{"colorhash", "image", 94},
	{"crop", "image", 65},
	{"blockhash", "image", 90},
	{"blockmean-0", "image", 90},
	{"blockmean-1", "image", 90},
	{"cv-average", "image", 90},
	{"cv-phash", "image", 90},
	{"marr-hildreth", "image", 85},
	{"radial-variance", "image", 90},
	{"color-moment", "image", 90},
	{"lib-dct", "image", 90},
	{"lib-mh", "image", 85},
	{"radon", "image", 90},
	{"vpdq", "video", 80},
	{"mpeg7", "video", 95},
	{"videohash", "video", 90},
	{"tmk", "video", 70},
	{"phash-video", "video", 80},
	{"chromaprint", "audio", 90},
	{"audfprint", "audio", 50},
	{"bark", "audio", 90},
	{"ssdeep", "file", 85},
	{"tlsh", "file", 75},
	{"sdhash", "file", 80},
	{"lzjd", "file", 80},
	{"minhash", "text", 85},
	{"simhash", "text", 90},
	{"phash-text", "text", 70},
}

// Status reports progress of an individual scan.
type Status struct {
	State, Error             string
	Processed, Total, Failed int
}
type task struct {
	Status
	cancel context.CancelFunc
}

var jobs = struct {
	sync.Mutex
	active map[string]*task
}{active: map[string]*task{}}

// Find resolves an algorithm ID from the catalog.
func Find(id string) (Algorithm, bool) {
	for _, a := range Catalog {
		if a.ID == id {
			return a, true
		}
	}
	return Algorithm{}, false
}

// Progress returns a snapshot of scan statuses.
func Progress() map[string]Status {
	jobs.Lock()
	defer jobs.Unlock()
	m := map[string]Status{}
	for id, t := range jobs.active {
		m[id] = t.Status
	}
	return m
}

// Cancel requests cancellation of one active scan.
func Cancel(id string) {
	jobs.Lock()
	defer jobs.Unlock()
	if t := jobs.active[id]; t != nil && t.cancel != nil {
		t.cancel()
	}
}

// Start publishes a scan only after all of its matching results are ready.
func Start(conf *config.Config, id string, minimum float64, incremental bool) error {
	alg, ok := Find(id)
	if !ok || math.IsNaN(minimum) || minimum < 0 || minimum > 100 {
		return errors.New("invalid scan settings")
	}
	jobs.Lock()
	if t := jobs.active[id]; t != nil && t.cancel != nil {
		jobs.Unlock()
		return errors.New("scan is running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &task{Status: Status{State: "running"}, cancel: cancel}
	jobs.active[id] = t
	jobs.Unlock()
	entity.AsyncJobAdd()
	go func() {
		defer entity.AsyncJobDone()
		defer cancel()
		err := scan(ctx, conf, alg, minimum, incremental, t)
		jobs.Lock()
		defer jobs.Unlock()
		t.cancel = nil
		switch {
		case ctx.Err() != nil:
			t.State = "cancelled"
		case err != nil:
			t.State = "failed"
			t.Error = err.Error()
		case t.Failed > 0:
			t.State = "partial"
		default:
			t.State = "complete"
		}
	}()
	return nil
}

var background sync.Mutex
var slots = make(chan struct{}, 1)

// RunIncremental refreshes enabled scans, serializing background work.
func RunIncremental(ctx context.Context, conf *config.Config) {
	if !background.TryLock() {
		return
	}
	defer background.Unlock()
	if !conf.Settings().Features.Library {
		return
	}
	var scans []entity.SimilarityScan
	if err := conf.Db().Where("incremental = ?", true).Order("algorithm").Find(&scans).Error; err != nil {
		return
	}
	for _, s := range scans {
		if ctx.Err() != nil {
			return
		}
		if err := Start(conf, s.Algorithm, s.Minimum, true); err != nil {
			continue
		}
		for Progress()[s.Algorithm].State == "running" {
			select {
			case <-ctx.Done():
				Cancel(s.Algorithm)
				return
			case <-time.After(time.Second):
			}
		}
	}
}

type source struct {
	FileUID, FileHash, FileName, MediaType, PhotoCaption string
	PhotoUID                                             string
}
type input struct {
	UID      string          `json:"uid"`
	Path     string          `json:"path"`
	Visual   string          `json:"visual"`
	Kind     string          `json:"kind"`
	Caption  string          `json:"caption"`
	Revision string          `json:"revision"`
	Data     json.RawMessage `json:"data,omitempty"`
}
type reply struct {
	Ready, Done                bool
	Error, Left, Right, Detail string
	Data                       json.RawMessage
	Score, Native              float64
}

// sourceQuery selects active original media and their current parent items.
func sourceQuery(db *gorm.DB) *gorm.DB {
	return db.Table("files").Joins("JOIN photos ON photos.id = files.photo_id").
		Where("files.file_root = ? AND files.file_missing = FALSE AND files.file_sidecar = FALSE AND files.deleted_at IS NULL AND photos.deleted_at IS NULL", entity.RootOriginals).
		Where("files.media_type IN ?", []string{"image", "raw", "animated", "live", "video", "audio"})
}

// kindOf returns the filter category of an indexed file.
func kindOf(t string) string {
	switch t {
	case "audio":
		return "audio"
	case "video", "live", "animated":
		return "video"
	default:
		return "photo"
	}
}

// scan launches a local extractor and atomically switches to the new evidence set.
func scan(ctx context.Context, conf *config.Config, a Algorithm, minimum float64, incremental bool, t *task) error {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	db := conf.Db().WithContext(ctx)
	setting := entity.SimilarityScan{Algorithm: a.ID, Minimum: minimum, Incremental: incremental}
	if a.ID == "sha1" {
		return db.Save(&setting).Error
	}
	var sources []source
	q := sourceQuery(db)
	switch a.Kind {
	case "image":
		q = q.Where("files.media_type <> 'audio'")
	case "audio":
		q = q.Where("files.media_type IN ?", []string{"video", "live", "audio"})
	case "video":
		q = q.Where("files.media_type IN ?", []string{"video", "live", "animated"})
	}
	if err := q.Select("files.file_uid, files.file_hash, files.file_name, files.media_type, photos.photo_caption, photos.photo_uid").Order("files.id").Scan(&sources).Error; err != nil {
		return err
	}
	jobs.Lock()
	t.Total = len(sources)
	jobs.Unlock()
	hashByUID := make(map[string]string, len(sources))
	runtimeVersion, _ := os.ReadFile("/opt/photoprism/similarity/runtime.sha256")
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(engine+string(runtimeVersion)+os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON"))))
	manifest := sha256.New()
	originals := conf.OriginalsPath()
	var textRuntime string
	if a.Kind == "text" {
		model := os.Getenv("PHOTOPRISM_WHISPER_MODEL")
		if model == "" {
			model = "/opt/photoprism/similarity/ggml-base.bin"
		}
		textRuntime = os.Getenv("PHOTOPRISM_OCR_LANGUAGES") + model
		if st, e := os.Stat(model); e == nil {
			textRuntime += fmt.Sprint(st.ModTime().UnixNano(), "/", st.Size())
		}
	}
	prepare := func(sources []source) ([]input, error) {
		inputs := make([]input, len(sources))
		group, prepareCtx := errgroup.WithContext(ctx)
		// Overlap filesystem lookups without flooding the originals mount.
		group.SetLimit(4)
		for i, s := range sources {
			group.Go(func() error {
				if err := prepareCtx.Err(); err != nil {
					return err
				}
				filename, err := fs.SafeJoin(originals, s.FileName)
				if err != nil {
					return err
				}
				in := input{UID: s.FileUID, Path: filename, Visual: filename, Kind: kindOf(s.MediaType), Caption: s.PhotoCaption}
				if in.Kind == "photo" && (a.Kind == "image" || a.Kind == "text") {
					if mf, e := photoprism.NewMediaFile(filename); e == nil {
						if preview, e := mf.PreviewImage(); e == nil {
							in.Visual = preview.FileName()
						}
					}
				}
				key := version + s.FileHash
				if a.Kind == "text" {
					key += s.PhotoCaption + textRuntime
				}
				if in.Visual != filename {
					if st, e := os.Stat(in.Visual); e == nil {
						key += fmt.Sprint(st.ModTime().UnixNano(), "/", st.Size())
					}
				}
				in.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
				inputs[i] = in
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
		// Keep the manifest stable regardless of workers' completion order.
		for i, in := range inputs {
			fmt.Fprintln(manifest, in.UID, in.Revision)
			hashByUID[in.UID] = sources[i].FileHash
		}
		return inputs, nil
	}
	var old entity.SimilarityScan
	if err := db.Where("algorithm = ?", a.ID).Limit(1).Find(&old).Error; err != nil {
		return err
	}
	var prepared []input
	if old.Generation != "" && old.Manifest != "" && old.Minimum == minimum {
		// Keep the fast path for unchanged scans with published results.
		var err error
		prepared, err = prepare(sources)
		if err != nil {
			return err
		}
		if old.Manifest == hex.EncodeToString(manifest.Sum(nil)) {
			jobs.Lock()
			t.Processed = t.Total
			jobs.Unlock()
			return db.Model(&old).Where("generation = ?", old.Generation).UpdateColumn("incremental", incremental).Error
		}
	}
	python := os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON")
	if python == "" {
		python = "/opt/photoprism/similarity/bin/python"
		if _, e := os.Stat(python); e != nil {
			python = "python3"
		}
	}
	cmd := exec.CommandContext(ctx, python, "-u", "-c", engine, a.ID, fmt.Sprint(minimum))
	cmd.Env = append(os.Environ(), "PP_SCAN_FFMPEG="+conf.FFmpegBin(), "PP_SCAN_FFPROBE="+conf.FFprobeBin(), "PP_SCAN_CACHE="+filepath.Join(conf.CachePath(), "similarity"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = stdin.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Cancel()
			_ = cmd.Wait()
		}
	}()
	dec, enc := json.NewDecoder(stdout), json.NewEncoder(stdin)
	var r reply
	if err = dec.Decode(&r); err != nil {
		return err
	}
	if !r.Ready {
		return fmt.Errorf("extractor: %s", r.Error)
	}
	for start := 0; start < len(sources); start += 128 {
		end := min(len(sources), start+128)
		var batch []input
		if prepared != nil {
			batch = prepared[start:end]
		} else if batch, err = prepare(sources[start:end]); err != nil {
			return err
		}
		uids := make([]string, len(batch))
		for i, v := range batch {
			uids[i] = v.UID
		}
		var prints []entity.SimilarityPrint
		if err = db.Where("algorithm = ? AND file_uid IN ?", a.ID, uids).Find(&prints).Error; err != nil {
			return err
		}
		cached := make(map[string]entity.SimilarityPrint, len(prints))
		for _, p := range prints {
			cached[p.FileUID] = p
		}
		for _, in := range batch {
			if p, ok := cached[in.UID]; ok && p.Revision == in.Revision {
				in.Data = p.Data
			}
			if err = enc.Encode(in); err != nil {
				return err
			}
			r = reply{}
			if err = dec.Decode(&r); err != nil {
				return err
			}
			if r.Error != "" {
				jobs.Lock()
				t.Failed++
				t.Error = r.Error
				jobs.Unlock()
			} else if in.Data == nil {
				p := entity.SimilarityPrint{Algorithm: a.ID, FileUID: in.UID, Revision: in.Revision, Data: r.Data}
				if err = db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&p).Error; err != nil {
					return err
				}
			}
			jobs.Lock()
			t.Processed++
			jobs.Unlock()
		}
	}
	if err = enc.Encode(map[string]bool{"match": true}); err != nil {
		return err
	}
	_ = stdin.Close()
	generation := rnd.GenerateUID('s')
	batch := make([]entity.SimilarityMatch, 0, 100)
	published := false
	defer func() {
		if !published {
			conf.Db().Where("generation = ?", generation).Delete(&entity.SimilarityMatch{})
		}
	}()
	for {
		r = reply{}
		if err = dec.Decode(&r); err != nil {
			return err
		}
		if r.Error != "" {
			return errors.New(r.Error)
		}
		if !r.Done {
			batch = append(batch, entity.SimilarityMatch{Generation: generation, Algorithm: a.ID, LeftUID: r.Left, RightUID: r.Right, LeftHash: hashByUID[r.Left], RightHash: hashByUID[r.Right], Score: r.Score, Native: r.Native, Detail: r.Detail})
		}
		if len(batch) == cap(batch) || r.Done && len(batch) > 0 {
			if err = db.Create(&batch).Error; err != nil {
				return err
			}
			batch = batch[:0]
		}
		if r.Done {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		return err
	}
	setting.Generation = generation
	setting.Manifest = hex.EncodeToString(manifest.Sum(nil))
	if t.Failed > 0 {
		setting.Manifest = ""
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		var current entity.SimilarityScan
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("algorithm = ?", a.ID).Limit(1).Find(&current).Error; e != nil {
			return e
		}
		if current.Generation != old.Generation {
			return errors.New("another scan has published newer results")
		}
		if e := tx.Save(&setting).Error; e != nil {
			return e
		}
		return tx.Where("generation = ? AND algorithm = ?", old.Generation, a.ID).Delete(&entity.SimilarityMatch{}).Error
	})
	published = err == nil
	return err
}
