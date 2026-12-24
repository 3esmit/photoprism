package similarity

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"gorm.io/gorm"
	"io"
	"os"
	"os/exec"
	"sync"
)

//go:embed frame_review.py
var frameReviewScript string

type FrameHit struct {
	Left, Right int
	Score       float64
	Transform   string
}
type FramePage struct {
	Hits         []FrameHit
	Total        int
	Best, Native float64
	Detail       string
	Partial      bool
	Left, Right  Item
}
type FrameQuery struct {
	Left, Right, Algorithm string
	Minimum, Maximum       float64
	Offset, Count          int
}
type frameReviewer struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	enc     *json.Encoder
	dec     *json.Decoder
	version string
}

func (r *frameReviewer) close() {
	if r.in != nil {
		r.in.Close()
	}
	if r.cmd != nil {
		r.cmd.Wait()
	}
}
func (r *frameReviewer) start(ctx context.Context) error {
	if r.cmd != nil {
		return nil
	}
	python := os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON")
	if python == "" {
		python = "/opt/photoprism/similarity/bin/python"
		if _, err := os.Stat(python); err != nil {
			python = "python3"
		}
	}
	cmd := exec.CommandContext(ctx, python, "-u", "-c", frameReviewScript, engine)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		return err
	}
	r.cmd, r.in, r.enc, r.dec = cmd, in, json.NewEncoder(in), json.NewDecoder(out)

	return nil
}

func (r *frameReviewer) review(db *gorm.DB, a Algorithm, m entity.SimilarityMatch, minimum, maximum float64, offset, count int) (FramePage, error) {
	page := FramePage{Hits: []FrameHit{}}
	if m.Inputs == "" {
		page.Partial = true
		return page, nil
	}
	if r.version == "" {
		r.version = fingerprintVersion()
	}
	var records []entity.SimilarityPrint
	if err := db.Where("algorithm=? AND file_uid IN ?", a.extractor(), []string{m.LeftUID, m.RightUID}).Find(&records).Error; err != nil {
		return page, err
	}
	var left, right entity.SimilarityPrint
	for _, record := range records {
		if record.FileUID == m.LeftUID {
			left = record
		} else {
			right = record
		}
	}
	if pairInputs(left.Revision, right.Revision) != m.Inputs || left.Revision != inputRevision(r.version+m.LeftHash, "", "") || a.ID == "vpdq" && right.Revision != inputRevision(r.version+m.RightHash, "", "") {
		page.Partial = true
		return page, nil
	}
	key := reviewKey{a.ID, m.LeftUID, m.RightUID, m.Inputs, m.Detail, minimum, maximum}
	if cached, ok := storedFrames(key); ok {
		return frameSlice(cached, offset, count), nil
	}
	if err := r.start(db.Statement.Context); err != nil {
		return page, err
	}
	limit := count
	if offset == 0 && count > 0 {
		limit = max(count, 2048)
	}
	var first, delta, hits int
	var alignment *int
	if a.ID == "vpdq" {
		if _, err := fmt.Sscanf(m.Detail, "%ds, offset %ds, %d frames", &first, &delta, &hits); err == nil && hits > 0 {
			alignment = &delta
		}
	}
	request := struct {
		Alignment        *int
		Algorithm        string
		Left, Right      json.RawMessage
		Minimum, Maximum float64
		Offset, Count    int
	}{alignment, a.extractor(), left.Data, right.Data, minimum, maximum, offset, limit}
	if err := r.enc.Encode(request); err != nil {
		return page, err
	}
	if err := r.dec.Decode(&page); err != nil {
		return page, err
	}
	if offset == 0 && count > 0 && !page.Partial && len(page.Hits) == page.Total {
		rememberFrames(key, page)
	}
	if len(page.Hits) > count {
		page.Hits = page.Hits[:count]
	}
	return page, nil
}

func visibleFile(db *gorm.DB, s *entity.Session, uid string) (Item, error) {
	var row struct {
		FileUID, PhotoUID, FileHash, FileName, MediaType string
		FileWidth, FileHeight                            int
		FileSize                                         int64
	}
	q := search.ScopeVisiblePhotos(sourceQuery(db), s)
	err := q.Select("files.file_uid,photos.photo_uid,files.file_hash,files.file_name,files.media_type,files.file_width,files.file_height,files.file_size").Where("files.file_uid=?", uid).Take(&row).Error
	return Item{UID: row.PhotoUID, FileUID: row.FileUID, Name: row.FileName, Hash: row.FileHash, Kind: kindOf(row.MediaType), Size: row.FileSize, Width: row.FileWidth, Height: row.FileHeight}, err
}

func ComparisonFrames(db *gorm.DB, s *entity.Session, q FrameQuery) (FramePage, error) {
	var page FramePage
	a, ok := Find(q.Algorithm)
	if !ok || a.Kind != "photo-in-video" && a.ID != "vpdq" || q.Offset < 0 || q.Count < 1 || q.Count > 250 || q.Minimum < 0 || q.Maximum > 100 || q.Minimum > q.Maximum {
		return page, errors.New("invalid frame query")
	}
	left, err := visibleFile(db, s, q.Left)
	if err != nil {
		return page, err
	}
	right, err := visibleFile(db, s, q.Right)
	if err != nil {
		return page, err
	}
	var m entity.SimilarityMatch
	err = db.Table("similarity_matches").Joins("JOIN similarity_scans sc ON sc.algorithm=similarity_matches.algorithm AND sc.generation=similarity_matches.generation").Where("sc.algorithm=? AND left_uid=? AND right_uid=? AND left_hash=? AND right_hash=? AND score>=?", a.ID, left.FileUID, right.FileUID, left.Hash, right.Hash, q.Minimum).Take(&m).Error
	if err != nil {
		return page, err
	}
	if a.ID == "vpdq" && m.Score > q.Maximum {
		return page, gorm.ErrRecordNotFound
	}
	var reviewer frameReviewer
	defer reviewer.close()
	page, err = reviewer.review(db, a, m, q.Minimum, q.Maximum, q.Offset, q.Count)
	page.Left, page.Right = left, right
	return page, err
}

// Bounded cache of fully enumerated short reviews. The caller checks file access,
// published evidence and both signature revisions before consulting this cache.
type reviewKey struct {
	Algorithm, Left, Right, Inputs, Detail string
	Minimum, Maximum                       float64
}
type cachedReview struct {
	key  reviewKey
	page FramePage
}

var reviews struct {
	sync.Mutex
	entries []cachedReview
}

func storedFrames(key reviewKey) (FramePage, bool) {
	reviews.Lock()
	defer reviews.Unlock()
	for _, e := range reviews.entries {
		if e.key == key {
			return e.page, true
		}
	}
	return FramePage{}, false
}
func rememberFrames(key reviewKey, page FramePage) {
	reviews.Lock()
	defer reviews.Unlock()
	if len(reviews.entries) >= 16 {
		reviews.entries = reviews.entries[1:]
	}
	reviews.entries = append(reviews.entries, cachedReview{key, page})
}
func frameSlice(page FramePage, offset, count int) FramePage {
	start := min(offset, len(page.Hits))
	page.Hits = page.Hits[start : start+min(count, len(page.Hits)-start)]
	return page
}
