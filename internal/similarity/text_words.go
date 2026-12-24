package similarity

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

type textVocabulary map[string]bool

var vocabularies sync.Map
var wordParts = regexp.MustCompile(`[\pL]+|[\pN]+`)

// Use the same word lists as the installed recognition models, including
// inflected words. Extraction is serialized by textWorker and reused in memory.
func ocrVocabulary(ctx context.Context, lang string) (textVocabulary, error) {
	prefix := os.Getenv("TESSDATA_PREFIX")
	key := prefix + "/" + lang
	if v, ok := vocabularies.Load(key); ok {
		return v.(textVocabulary), nil
	}
	dir, err := os.MkdirTemp("", "photoprism-ocr-words-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	words := textVocabulary{}
	for _, l := range strings.Split(lang, "+") {
		if l == "" || filepath.Base(l) != l || strings.ContainsAny(l, "*?[]") {
			return nil, errors.New("invalid OCR language")
		}
		model := filepath.Join(prefix, l+".traineddata")
		if prefix == "" {
			files, _ := filepath.Glob("/usr/share/tesseract-ocr/*/tessdata/" + l + ".traineddata")
			if len(files) == 0 {
				return nil, errors.New("OCR vocabulary unavailable")
			}
			model = files[len(files)-1]
		}
		chars, graph, list := filepath.Join(dir, l+".lstm-unicharset"), filepath.Join(dir, l+".lstm-word-dawg"), filepath.Join(dir, l+".txt")
		if err = exec.CommandContext(ctx, "combine_tessdata", "-e", model, chars, graph).Run(); err != nil {
			return nil, err
		}
		if err = exec.CommandContext(ctx, "dawg2wordlist", chars, graph, list).Run(); err != nil {
			return nil, err
		}
		f, e := os.Open(list)
		if e != nil {
			return nil, e
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			words[strings.ToLower(scanner.Text())] = true
		}
		err = scanner.Err()
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	if len(words) == 0 {
		return nil, errors.New("empty OCR vocabulary")
	}
	vocabularies.Store(key, words)
	return words, nil
}

// Reject a whole unreliable line: removing individual unreadable words can
// make two identical sentences look different. Numbers require word context.
func (v textVocabulary) meaningful(line string) bool {
	letters, words := 0, 0
	numeric := false
	for _, w := range wordParts.FindAllString(strings.ToLower(line), -1) {
		r := []rune(w)
		if unicode.IsNumber(r[0]) {
			numeric = true
			continue
		}
		if len(r) == 1 {
			if !strings.Contains("aeoàié", w) && !(w == "r" && strings.Contains(strings.ToLower(line), "r$")) {
				return false
			}
			continue
		}
		if !v[w] {
			return false
		}
		letters += len(r)
		words++
	}
	return words >= 2 && letters >= 8 || numeric && words >= 1 && letters >= 4
}
