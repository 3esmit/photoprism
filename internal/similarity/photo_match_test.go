package similarity

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"math/rand"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Use independent big.Int bit arithmetic as a reference for every binary
// algorithm, including byte padding, PDQ ties, and each exact score boundary.
func TestPhotoBinaryScannerEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(543))
	for id, width := range photoHashWidth {
		t.Run(id, func(t *testing.T) {
			stride := (width + 7) / 8
			left := make([]byte, stride*photoVariants(id))
			right := make([]byte, len(left))
			rng.Read(left)
			rng.Read(right)
			if id == "colorhash" {
				left[0] &= 3
				right[0] &= 3
			}
			raw := func(v []byte) []byte {
				var hashes []string
				for j := 0; j < len(v); j += stride {
					h := hex.EncodeToString(v[j : j+stride])
					hashes = append(hashes, h[len(h)-(width+3)/4:])
				}
				b, _ := json.Marshal([]any{[]any{"0", hashes}})
				return b
			}
			a, ok := decodePhotoSignature(id, raw(left))
			if !ok {
				t.Fatal("invalid left")
			}
			b, ok := decodePhotoSignature(id, raw(right))
			if !ok {
				t.Fatal("invalid right")
			}
			packed := packPhotoSignature(a)
			if !bytes.Equal(left, packed) {
				t.Fatal("packing changed bytes")
			}
			if _, ok = unpackPhotoSignature(id, packed[:len(packed)-1]); ok {
				t.Fatal("partial signature accepted")
			}
			distance, variant := width+1, 0
			for j := 0; j < len(left); j += stride {
				x := new(big.Int).SetBytes(left[j : j+stride])
				y := new(big.Int).SetBytes(right[:stride])
				d := strings.Count(x.Xor(x, y).Text(2), "1")
				if d < distance {
					distance, variant = d, j/stride
				}
			}
			score, native, detail := scoreBinaryPhoto(id, a, b)
			want := 100 * (1 - float64(distance)/float64(width))
			note := "0 / 0"
			if id == "pdq" {
				note = photoTransformDetails[variant]
			}
			if score != want || int(native) != distance || detail != note {
				t.Fatalf("got %v %v %q, want %v %d %q", score, native, detail, want, distance, note)
			}
			for d := 0; d <= width; d++ {
				score := 100 * (1 - float64(d)/float64(width))
				if photoRadius(width, score) != d || photoRadius(width, math.Nextafter(score, math.Inf(1))) != d-1 {
					t.Fatalf("incorrect threshold at distance %d", d)
				}
			}
		})
	}
}

func binaryTestFile(id uint, owner, file string, hashes map[string]byte) photoMatchFile {
	f := photoMatchFile{ID: id, Item: Item{UID: owner, FileUID: file}, Prints: map[string]photoSignature{}}
	for alg, b := range hashes {
		f.Prints[alg] = photoSignature{bytes.Repeat([]byte{b}, ((photoHashWidth[alg]+7)/8)*photoVariants(alg))}
	}
	return f
}

func TestPhotoMatchPhysicalQuorumAndRanges(t *testing.T) {
	files := []photoMatchFile{
		binaryTestFile(1, "a", "a1", map[string]byte{"ahash": 0, "dhash": 0}),
		binaryTestFile(2, "a", "a2", map[string]byte{"ahash": 0xff, "dhash": 0xff}),
		binaryTestFile(3, "b", "b1", map[string]byte{"ahash": 0, "dhash": 0xff}),
	}
	match := func(f Filter) ([]PhotoMatchPair, error) {
		c, err := newPhotoMatchCatalog(files, nil, f)
		if err != nil {
			return nil, err
		}
		defer c.close()
		p, _, _, err := c.page(context.Background(), "", photoMatchPosition{}, 4)
		return p, err
	}
	f := Filter{Minimum: map[string]float64{"ahash": 90, "dhash": 90}, Quorum: 2, Stack: "unstacked"}
	if pairs, err := match(f); err != nil || len(pairs) != 0 {
		t.Fatalf("quorum split across physical files: %v %v", pairs, err)
	}
	files[1].Prints["ahash"] = photoSignature{[]byte{0, 0, 0, 0, 0, 0, 0, 1}}
	f.Maximum = map[string]float64{"ahash": 99}
	pairs, err := match(f)
	if err != nil || len(pairs) != 1 || pairs[0].Left.FileUID != "a2" || len(pairs[0].Evidence) != 2 {
		t.Fatalf("range discarded valid physical witness: %v %v", pairs, err)
	}
}

func TestPhotoMatchDirectionAndNativePagination(t *testing.T) {
	pdq := func(id uint, owner, file string, base byte) photoMatchFile {
		return binaryTestFile(id, owner, file, map[string]byte{"pdq": base})
	}
	files := []photoMatchFile{pdq(3, "a", "f3", 0xff), pdq(2, "b", "f2", 0), pdq(1, "b", "f1", 0)}
	// The lower-ID versions have a rotated variant equal to the higher-ID
	// photo's base. Reversing the scanner order would miss the hit.
	for _, i := range []int{1, 2} {
		copy(files[i].Prints["pdq"].data[32:64], bytes.Repeat([]byte{0xff}, 32))
	}
	c, err := newPhotoMatchCatalog(files, nil, Filter{Minimum: map[string]float64{"pdq": 100}, Quorum: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	page, pos, more, err := c.page(context.Background(), "", photoMatchPosition{}, 1)
	if err != nil || !more || len(page) != 1 || page[0].Left.FileUID != "f3" || page[0].Evidence[0].Detail != "0 / 0 rotate 90" || page[0].Evidence[0].LeftFile != "f1" {
		t.Fatalf("unexpected first page: %v %v %v", page, more, err)
	}
	page, pos, more, err = c.page(context.Background(), "", pos, 1)
	if err != nil || more || len(page) != 1 || !page[0].Stacked || !pos.Native {
		t.Fatalf("unexpected native page: %v %v %v", page, more, err)
	}
	page, _, more, err = c.page(context.Background(), "", pos, 1)
	if err != nil || more || len(page) != 0 {
		t.Fatalf("native continuation repeated: %v %v", page, err)
	}
	page, _, _, err = c.page(context.Background(), "f2", photoMatchPosition{}, 5)
	if err != nil || len(page) != 2 || page[0].Left.FileUID != "f2" || page[1].Left.FileUID != "f2" {
		t.Fatalf("source was not fixed: %v %v", page, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err = c.page(cancelled, "", photoMatchPosition{}, 1); err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestPhotoMatchBlockSearchAgainstExhaustive(t *testing.T) {
	rng := rand.New(rand.NewSource(44))
	files := make([]photoMatchFile, 280)
	for i := range files {
		uid := fmt.Sprintf("p%04d", i)
		files[i] = binaryTestFile(uint(i+1), uid, "f"+uid, map[string]byte{"dhash": 0, "phash": 0, "pdq": 0})
		for _, s := range files[i].Prints {
			rng.Read(s.data)
		}
		// Near duplicates have sparse differences in different algorithms.
		if i%7 == 1 {
			for _, id := range []string{"dhash", "phash", "pdq"} {
				v := files[i].Prints[id].data
				copy(v, files[i-1].Prints[id].data)
				v[0] ^= 1
				if id == "pdq" {
					v[32] ^= 2
				}
			}
		}
	}
	labels := func(pairs []PhotoMatchPair) []string {
		var out []string
		for _, p := range pairs {
			out = append(out, p.Left.FileUID+"/"+p.Right.FileUID+fmt.Sprint(p.Evidence))
		}
		return out
	}
	for _, f := range []Filter{
		{Minimum: map[string]float64{"dhash": 98}, Quorum: 1},
		{Minimum: map[string]float64{"pdq": 99}, Quorum: 1},
		{Minimum: map[string]float64{"dhash": 92, "pdq": 98, "phash": 55}, Quorum: 2},
	} {
		c, err := newPhotoMatchCatalog(files, nil, f)
		if err != nil {
			t.Fatal(err)
		}
		indexed, _, _, err := c.page(context.Background(), "", photoMatchPosition{}, 1000)
		if err != nil {
			t.Fatal(err)
		}
		c.index = map[string]*photoBlockIndex{}
		direct, _, _, err := c.page(context.Background(), "", photoMatchPosition{}, 1000)
		if err != nil || len(direct) == 0 || !slices.Equal(labels(indexed), labels(direct)) {
			t.Fatalf("candidates changed exact hits: %v, %d/%d, err=%v", f, len(indexed), len(direct), err)
		}
		c.close()
	}
}

func BenchmarkPhotoBinaryComparison(b *testing.B) {
	rng := rand.New(rand.NewSource(123))
	for _, id := range []string{"dhash", "pdq", "blockmean-1", "lib-mh"} {
		b.Run(id, func(b *testing.B) {
			size := (photoHashWidth[id] + 7) / 8 * photoVariants(id)
			l, r := photoSignature{make([]byte, size)}, photoSignature{make([]byte, size)}
			rng.Read(l.data)
			rng.Read(r.data)
			b.ReportAllocs()
			for b.Loop() {
				scoreBinaryPhoto(id, l, r)
			}
		})
	}
}

func TestPhotoZeroScoreInclusive(t *testing.T) {
	files := []photoMatchFile{binaryTestFile(2, "a", "left", map[string]byte{"dhash": 0}), binaryTestFile(1, "b", "right", map[string]byte{"dhash": 255}), binaryTestFile(3, "c", "missing", nil)}
	c, err := newPhotoMatchCatalog(files, nil, Filter{Minimum: map[string]float64{"dhash": 0}, Maximum: map[string]float64{"dhash": 0}, Quorum: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	hits, _, _, err := c.page(context.Background(), "", photoMatchPosition{}, 8)
	if err != nil || len(hits) != 1 || hits[0].Evidence[0].Score != 0 || hits[0].Evidence[0].Native != 64 {
		t.Fatalf("wanted the valid zero score and original distance: %v %v", hits, err)
	}
}

func TestPhotoBinaryCompareWithScanner(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	type sample struct {
		ID          string
		Left, Right json.RawMessage
	}
	var inputs []sample
	var expected []photoSpecialScore
	rng := rand.New(rand.NewSource(923791))
	for id, width := range photoHashWidth {
		print := func() json.RawMessage {
			hs := make([]string, photoVariants(id))
			for j := range hs {
				raw := make([]byte, (width+7)/8)
				rng.Read(raw)
				if id == "colorhash" {
					raw[0] &= 3
				}
				h := hex.EncodeToString(raw)
				hs[j] = h[len(h)-(width+3)/4:]
			}
			data, _ := json.Marshal([]any{[]any{"0", hs}})
			return data
		}
		l, r := print(), print()
		a, _ := decodePhotoSignature(id, l)
		b, _ := decodePhotoSignature(id, r)
		score, native, detail := scoreBinaryPhoto(id, a, b)
		inputs = append(inputs, sample{id, l, r})
		expected = append(expected, photoSpecialScore{Score: score, Native: native, Detail: detail})
	}
	const script = `import json,sys
scanner={"__name__":"oracle"}
exec(sys.argv[1],scanner)
out=[]
for s in json.load(sys.stdin):
    score,native,detail=scanner["compare"](s["ID"],s["Left"],s["Right"])
    out.append({"Score":score,"Native":native,"Detail":detail})
json.dump(out,sys.stdout)
`
	cmd := exec.Command(python, "-c", script, engine)
	data, _ := json.Marshal(inputs)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scanner: %v %s", err, out)
	}
	var got []photoSpecialScore
	if err = json.Unmarshal(out, &got); err != nil || !slices.Equal(got, expected) {
		t.Fatalf("scanner and Go disagree: %v, %v, expected %v", err, got, expected)
	}
}

// Synthetic catalog benchmarks include a full 100k-owner traversal (including
// index construction) and twenty independent one-to-library dense passes.
// The planted duplicates make the exact sparse global result reproducible.
func BenchmarkPhotoSearch100k(b *testing.B) {
	for _, id := range slices.Sorted(maps.Keys(photoHashWidth)) {
		b.Run(id, func(b *testing.B) {
			const n = 100_000
			rng := rand.New(rand.NewSource(231))
			files := make([]photoMatchFile, n)
			for i := range files {
				key := fmt.Sprintf("%06d", i)
				f := binaryTestFile(uint(i+1), "p"+key, "f"+key, map[string]byte{id: 0})
				v := f.Prints[id].data
				rng.Read(v)
				if id == "colorhash" {
					v[0] &= 3
				}
				if i%10_000 == 1 {
					copy(v, files[i-1].Prints[id].data)
				}
				files[i] = f
			}
			c, err := newPhotoMatchCatalog(files, nil, Filter{Minimum: map[string]float64{id: 100}, Quorum: 1})
			if err != nil {
				b.Fatal(err)
			}
			defer c.close()
			var global, firstPage time.Duration
			var heap uint64
			var times []time.Duration
			b.ResetTimer()
			for repeat := 0; repeat < b.N; repeat++ {
				c.index = nil
				runtime.GC()
				start := time.Now()
				first, _, more, err := c.page(context.Background(), "", photoMatchPosition{}, 1)
				firstPage += time.Since(start)
				if err != nil || !more || len(first) != 1 {
					b.Fatalf("incorrect first page: %v %v %v", first, more, err)
				}
				c.index = nil
				runtime.GC()
				start = time.Now()
				page, _, more, err := c.page(context.Background(), "", photoMatchPosition{}, 1000)
				global += time.Since(start)
				var mem runtime.MemStats
				runtime.ReadMemStats(&mem)
				heap = max(heap, mem.HeapInuse)
				if err != nil || more || len(page) != 10 {
					b.Fatalf("global returned %d, more=%v, err=%v", len(page), more, err)
				}
				c.index = nil
				for i := 0; i < 20; i++ {
					source := files[i*4999].Item.FileUID
					start = time.Now()
					_, _, more, err = c.page(context.Background(), source, photoMatchPosition{}, 1000)
					times = append(times, time.Since(start))
					if err != nil || more {
						b.Fatal("incomplete per-file search", err)
					}
				}
			}
			b.StopTimer()
			slices.Sort(times)
			b.ReportMetric(float64(global)/float64(time.Millisecond)/float64(b.N), "ms/global")
			b.ReportMetric(float64(firstPage)/float64(time.Millisecond)/float64(b.N), "ms/first-page")
			b.ReportMetric(float64(heap)/(1<<20), "MiB/heap-inuse")
			b.ReportMetric(float64(times[(len(times)-1)/2])/float64(time.Millisecond), "ms/file-p50")
			b.ReportMetric(float64(times[(len(times)*95+99)/100-1])/float64(time.Millisecond), "ms/file-p95")
		})
	}
}
