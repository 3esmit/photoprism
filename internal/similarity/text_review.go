package similarity

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/photoprism"
	"github.com/photoprism/photoprism/internal/thumb"
	"github.com/photoprism/photoprism/pkg/fs"
)

type textConfigKey struct{}

// WithTextReview enables cached OCR evidence for the similarity API.
func WithTextReview(ctx context.Context, conf *config.Config) context.Context {
	return context.WithValue(ctx, textConfigKey{}, conf)
}

var textWorker = make(chan struct{}, 1)
var errTextPending = errors.New("OCR pending")
var errTextReview = errors.New("open the comparison to review image text")

func parseTextTSV(data []byte, words textVocabulary) (textDocument, error) {
	var doc textDocument
	scan := bufio.NewScanner(bytes.NewReader(data))
	var width, height float64
	last := ""
	weak := false
	var line textLine
	flush := func() {
		if last == "" {
			return
		}
		if !weak && words.meaningful(line.Text) {
			doc.Lines = append(doc.Lines, line)
		} else {
			doc.Filtered = true
		}
	}
	for scan.Scan() {
		f := strings.SplitN(scan.Text(), "\t", 12)
		if len(f) != 12 {
			continue
		}
		if f[0] == "1" {
			w, _ := strconv.Atoi(f[8])
			h, _ := strconv.Atoi(f[9])
			width, height = float64(w), float64(h)
		}
		if f[0] != "5" || normalizeText(f[11]) == "" {
			continue
		}
		confidence, err := strconv.ParseFloat(f[10], 64)
		reliable := err == nil && confidence >= 90 && confidence <= 100
		if width <= 0 || height <= 0 {
			return doc, errors.New("invalid OCR geometry")
		}
		id := strings.Join(f[1:5], "/")
		if id != last {
			flush()
			weak = false
			x, _ := strconv.Atoi(f[6])
			y, _ := strconv.Atoi(f[7])
			w, _ := strconv.Atoi(f[8])
			h, _ := strconv.Atoi(f[9])
			line = textLine{Text: f[11], X: (float64(x) + float64(w)/2) / width, Y: (float64(y) + float64(h)/2) / height}
			last = id
		} else {
			line.Text += " " + f[11]
		}
		weak = weak || !reliable
	}
	flush()
	if width <= 0 || height <= 0 {
		return doc, errors.New("missing OCR page")
	}
	return doc, scan.Err()
}

func recognizeText(ctx context.Context, conf *config.Config, item Item, allowExtract bool) (textDocument, error) {
	var doc textDocument
	lang := os.Getenv("PHOTOPRISM_OCR_LANGUAGES")
	if lang == "" {
		lang = "por+eng"
	}
	path, err := fs.SafeJoin(conf.OriginalsPath(), item.Name)
	if err != nil || item.Hash == "" || item.Name == "" {
		return doc, errors.New("missing OCR source")
	}
	st, err := os.Stat(path)
	if err != nil || (item.Size > 0 && item.Size != st.Size()) {
		return doc, errors.New("OCR source changed")
	}
	visual := path
	// Read a JPEG or PNG directly. A same-stem sidecar can belong to a
	// different rendition with different lettering.
	if mf, e := photoprism.NewMediaFile(path); e == nil && !mf.IsPreviewImage() {
		if preview, e := mf.PreviewImage(); e == nil {
			visual = preview.FileName()
		}
	}
	variant := ""
	if visual != path {
		v, e := os.Stat(visual)
		if e != nil {
			return doc, e
		}
		variant = fmt.Sprintf("%d/%d", v.Size(), v.ModTime().UnixNano())
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte("review-tsv-2/"+lang+"/"+item.Hash+"/"+variant)))
	dir := filepath.Join(conf.CachePath(), "similarity", "ocr-review", key[:2])
	cache := filepath.Join(dir, key+".json")
	read := func() bool {
		data, e := os.ReadFile(cache)
		return e == nil && json.Unmarshal(data, &doc) == nil
	}
	if read() {
		return doc, nil
	}
	if !allowExtract {
		return doc, errTextPending
	}
	select {
	case textWorker <- struct{}{}:
	case <-ctx.Done():
		return doc, ctx.Err()
	}
	defer func() { <-textWorker }()
	if read() {
		return doc, nil
	}
	source, e := photoprism.NewMediaFile(path)
	if e != nil || !strings.EqualFold(source.Hash(), item.Hash) {
		return doc, errors.New("OCR source content changed")
	}
	// Prefer an existing oriented preview at review resolution. Do not generate
	// new library thumbnails, sidecars or originals from a review request.
	if mf, e := photoprism.NewMediaFile(visual); e == nil {
		if cached, e := thumb.Sizes[thumb.Fit1920].FileName(mf.Hash(), conf.ThumbCachePath()); e == nil && fs.FileExists(cached) {
			visual = cached
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tesseract", visual, "stdout", "-l", lang, "--psm", "11", "tsv")
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return doc, err
	}
	if err = cmd.Start(); err != nil {
		return doc, err
	}
	data, err := io.ReadAll(io.LimitReader(stdout, 2<<20))
	if err != nil || len(data) == 2<<20 {
		cancel()
	}
	if waitErr := cmd.Wait(); waitErr != nil {
		return doc, waitErr
	}
	if err != nil {
		return doc, err
	}
	words, err := ocrVocabulary(ctx, lang)
	if err != nil {
		return doc, err
	}
	doc, err = parseTextTSV(data, words)
	if err != nil {
		return doc, err
	}
	after, e := os.Stat(path)
	if e != nil || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return doc, errors.New("OCR source changed during recognition")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return doc, err
	}
	tmp, err := os.CreateTemp(dir, "ocr-")
	if err != nil {
		return doc, err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(doc)
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), cache)
	}
	return doc, err
}

// Review compares only distinct photo content from an already authorized
// finding. Batch writes read the cache and never run external tools in a DB
// transaction. Individual previews fill missing entries after releasing locks.
func reviewImageText(ctx context.Context, items []Item, extract bool) TextReview {
	conf, _ := ctx.Value(textConfigKey{}).(*config.Config)
	if conf == nil {
		return TextReview{}
	}
	photos := make([]Item, 0, len(items))
	seen := map[string]bool{}
	for _, item := range items {
		if item.Kind == "photo" && !seen[item.Hash] {
			photos = append(photos, item)
			seen[item.Hash] = item.Hash != ""
		}
	}
	if len(photos) < 2 {
		return TextReview{}
	}
	docs := make([]textDocument, len(photos))
	result := TextReview{State: "no_text"}
	for i, item := range photos {
		d, err := recognizeText(ctx, conf, item, extract)
		if err != nil {
			state := "unavailable"
			if errors.Is(err, errTextPending) {
				state = "pending"
			}
			return TextReview{State: state, Left: item.Name}
		}
		docs[i] = d
		for j := 0; j < i; j++ {
			r := compareText(docs[j], d)
			r.Left, r.Right = photos[j].Name, item.Name
			if r.State == "different" {
				return r
			}
			if r.needsReview() || result.State == "no_text" {
				result = r
			}
		}
	}
	return result
}

func (r *ReviewResult) checkText(ctx context.Context, items []Item, extract bool) {
	evidence := reviewImageText(ctx, items, extract)
	if evidence.State == "" {
		return
	}
	r.Text = &evidence
	if evidence.needsReview() && (r.Default == reviewSequence || r.Default == reviewStack) {
		r.Default, r.Reason = "review", "ocr_"+evidence.State
	}
	revisionEvidence := evidence
	if evidence.State == "pending" || evidence.State == "unavailable" {
		revisionEvidence.State = "unverified"
	}
	raw, _ := json.Marshal(revisionEvidence)
	r.Revision = fmt.Sprintf("%x", sha256.Sum256(append([]byte(r.Revision), raw...)))
}
