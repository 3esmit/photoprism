package similarity

import (
	"math"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// TextReview describes OCR evidence for the selected file versions. A matching
// transcript can never add a visual vote or certify that two photos are equal.
type TextReview struct {
	State                            string
	Left, Right, LeftText, RightText string `json:",omitempty"`
	Score                            *int   `json:",omitempty"`
}

type textLine struct {
	Text string
	X, Y float64 // Relative center, independent of image dimensions.
}

type textDocument struct {
	Lines     []textLine
	Uncertain bool
	Filtered  bool
}

func normalizeText(s string) string {
	r := []rune(strings.ToLower(norm.NFKD.String(s)))
	var b strings.Builder
	for i, c := range r {
		switch {
		case unicode.IsLetter(c), unicode.IsDigit(c), unicode.Is(unicode.Sc, c), strings.ContainsRune("%‰+=<>", c):
			b.WriteRune(c)
		case (c == '-' || c == '−' || c == '+') && i+1 < len(r) && unicode.IsDigit(r[i+1]):
			if c == '−' {
				c = '-'
			}
			b.WriteRune(c)
		case strings.ContainsRune(".,/:", c) && i > 0 && i+1 < len(r) && unicode.IsDigit(r[i-1]) && unicode.IsDigit(r[i+1]):
			if c == ',' {
				c = '.'
			}
			b.WriteRune(c)
		}
	}
	return b.String()
}

var quantities = regexp.MustCompile(`[+-]?[\p{Nd}]+(?:[./:-][\p{Nd}]+)*[%‰]?|[\p{Sc}%=<>+‰]`)

func textScore(a, b string) int {
	x, y := []rune(a), []rune(b)
	if a == b {
		return 100
	}
	size := max(len(x), len(y))
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x, y = x[:len(x)-1], y[:len(y)-1]
	}
	if len(x) > len(y) {
		x, y = y, x
	}
	row := make([]int, len(x)+1)
	for i := range row {
		row[i] = i
	}
	for i, cy := range y {
		last := row[0]
		row[0] = i + 1
		for j, cx := range x {
			old := row[j+1]
			cost := 1
			if cy == cx {
				cost = 0
			}
			row[j+1] = min(row[j]+1, old+1, last+cost)
			last = old
		}
	}
	return int(math.Round(100 * (1 - float64(row[len(x)])/float64(size))))
}

// Compare the changed words separately so that a long shared header cannot
// hide a negation or a different label. Token boundaries alone do not count.
func changedWords(left, right string) bool {
	words := func(text string) []string {
		var result []string
		for _, word := range strings.Fields(text) {
			if value := normalizeText(word); value != "" {
				result = append(result, value)
			}
		}
		return result
	}
	a, b := words(left), words(right)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	x, y := strings.Join(a, ""), strings.Join(b, "")
	return x != y && textScore(x, y) < 75
}

func joinedText(doc textDocument) string {
	var parts strings.Builder
	for _, l := range doc.Lines {
		parts.WriteString(normalizeText(l.Text))
	}
	return parts.String()
}

func compareText(a, b textDocument) TextReview {
	left, right := joinedText(a), joinedText(b)
	if len(left) > 4096 || len(right) > 4096 {
		return TextReview{State: "uncertain"}
	}
	if (a.Filtered || b.Filtered) && (left == "" || right == "") {
		return TextReview{State: "insufficient"}
	}
	if left == "" && right == "" {
		if a.Uncertain || b.Uncertain {
			return TextReview{State: "uncertain"}
		}
		return TextReview{State: "no_text"}
	}
	if (left == "" || right == "") && !a.Uncertain && !b.Uncertain {
		return TextReview{State: "insufficient"}
	}
	global := textScore(left, right)
	result := TextReview{State: "consistent", Score: &global}
	// Ignore reflow, capitalization and punctuation-only changes.
	if left != right {
		used := make([]bool, len(b.Lines))
		for _, l := range a.Lines {
			best := -1
			distance := math.Inf(1)
			for i, r := range b.Lines {
				if used[i] {
					continue
				}
				d := math.Abs(l.Y-r.Y)*2 + math.Abs(l.X-r.X)
				if d < distance {
					best, distance = i, d
				}
			}
			if (a.Filtered || b.Filtered) && (best < 0 || distance > 0.24) {
				continue
			}
			if best < 0 {
				result.State, result.LeftText = "different", l.Text
				break
			}
			r := b.Lines[best]
			used[best] = true
			lt, rt := normalizeText(l.Text), normalizeText(r.Text)
			local := textScore(lt, rt)
			if local < 90 || changedWords(l.Text, r.Text) || strings.Join(quantities.FindAllString(lt, -1), " ") != strings.Join(quantities.FindAllString(rt, -1), " ") {
				result.State, result.LeftText, result.RightText, result.Score = "different", l.Text, r.Text, &local
				break
			}
		}
		if result.State == "consistent" && (a.Filtered || b.Filtered) {
			return TextReview{State: "insufficient"}
		}
		if result.State == "consistent" && !a.Filtered && !b.Filtered {
			for i, v := range used {
				if !v {
					result.State, result.RightText = "different", b.Lines[i].Text
					break
				}
			}
		}
		if result.State == "consistent" && global < 90 && !a.Filtered && !b.Filtered {
			result.State = "different"
		}
	}
	if a.Uncertain || b.Uncertain {
		if result.State != "different" || left == "" || right == "" {
			result.State = "uncertain"
		}
	}
	return result
}

func (r TextReview) needsReview() bool {
	return r.State == "different" || r.State == "uncertain" || r.State == "unavailable" || r.State == "pending"
}
