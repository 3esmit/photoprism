package similarity

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPhotoSpecialSignature(t *testing.T) {
	hash := "0011223344556677"
	nan := make([]byte, 42*8)
	binary.NativeEndian.PutUint64(nan, math.Float64bits(math.NaN()))
	for _, c := range []struct {
		algorithm string
		raw       string
		valid     bool
	}{
		{"crop", `[["0",["` + hash + `","` + hash + `"]]]`, true},
		{"crop", `[[0,["` + hash + `"]]]`, false},
		{"crop", `[["0",["` + hash + `"]],["1",["` + hash + `"]]]`, false},
		{"crop", `[["0",[]]]`, false},
		{"crop", `[["0",["001122334455667G"]]]`, false},
		{"radon", `[["0",[` + strings.Repeat("0,", 39) + `255]]]`, true},
		{"radon", `[["0",[` + strings.Repeat("0,", 39) + `256]]]`, false},
		{"radon", `[["0",[` + strings.Repeat("0,", 39) + `null]]]`, false},
		{"radon", `[["0","AAAA"]]`, false},
		{"radial-variance", `[["0",["` + strings.Repeat("ff", 40) + `"]]]`, true},
		{"radial-variance", `[["0",["00"]]]`, false},
		{"color-moment", `[["0",["` + strings.Repeat("00", 42*8) + `"]]]`, true},
		{"color-moment", `[["0",["` + hex.EncodeToString(nan) + `"]]]`, false},
		{"ahash", `[["0",["` + hash + `"]]]`, false},
	} {
		if got := validPhotoSpecial(c.algorithm, json.RawMessage(c.raw)); got != c.valid {
			t.Errorf("%s signature %q: got %v, want %v", c.algorithm, c.raw, got, c.valid)
		}
	}
}

func syntheticSpecialRecord(b *testing.B, rng *rand.Rand, algorithm string) json.RawMessage {
	var data any
	switch algorithm {
	case "crop":
		hashes := make([]string, 8)
		for i := range hashes {
			hashes[i] = fmt.Sprintf("%016x", rng.Uint64())
		}
		data = hashes
	case "radon":
		values := make([]int, 40)
		for i := range values {
			values[i] = rng.IntN(256)
		}
		data = values
	case "radial-variance":
		values := make([]byte, 40)
		for i := range values {
			values[i] = byte(rng.Uint32())
		}
		data = []string{hex.EncodeToString(values)}
	case "color-moment":
		values := make([]byte, 42*8)
		for i := 0; i < len(values); i += 8 {
			binary.NativeEndian.PutUint64(values[i:], math.Float64bits(rng.Float64()*1e-3))
		}
		data = []string{hex.EncodeToString(values)}
	}
	raw, err := json.Marshal([][2]any{{"0", data}})
	if err != nil {
		b.Fatal(err)
	}
	return raw
}

// BenchmarkPhotoSpecialBatch measures warm scoring and the Go/Python round trip.
// Each batch contains 128 distinct neighbors of one deterministic signature.
func BenchmarkPhotoSpecialBatch(b *testing.B) {
	if os.Getenv("PHOTOPRISM_TEST_SIMILARITY") == "" {
		b.Skip("requires the similarity runtime")
	}
	for _, algorithm := range []string{"crop", "radial-variance", "color-moment", "radon"} {
		b.Run(algorithm, func(b *testing.B) {
			rng := rand.New(rand.NewPCG(2, 4))
			left := syntheticSpecialRecord(b, rng, algorithm)
			const batchSize = 128
			batches := make([][]photoSpecialInput, 16)
			for i := range batches {
				pairs := make([]photoSpecialInput, batchSize)
				for j := range pairs {
					pairs[j] = photoSpecialInput{left, syntheticSpecialRecord(b, rng, algorithm)}
				}
				batches[i] = pairs
			}
			var worker photoSpecialWorker
			defer worker.close()
			ctx := context.Background()
			start := time.Now()
			if _, err := worker.score(ctx, algorithm, batches[0]); err != nil {
				b.Fatal(err)
			}
			first := time.Since(start)
			durations := make([]time.Duration, b.N)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				start = time.Now()
				if _, err := worker.score(ctx, algorithm, batches[(i+1)%len(batches)]); err != nil {
					b.Fatal(err)
				}
				durations[i] = time.Since(start)
			}
			b.StopTimer()
			b.ReportMetric(float64(first.Microseconds())/1000, "cold-ms")
			slices.Sort(durations)
			for _, percentile := range []int{50, 95} {
				d := durations[(len(durations)*percentile+99)/100-1]
				b.ReportMetric(float64(d.Microseconds())/1000, fmt.Sprintf("p%d-ms", percentile))
			}
			b.ReportMetric(float64(b.N*batchSize)/b.Elapsed().Seconds(), "pairs/s")
		})
	}
}

// A blocked worker must stop when a subsequent batch's context is canceled.
func TestPhotoSpecialBatchCancellation(t *testing.T) {
	if os.Getenv("PHOTOPRISM_TEST_BLOCK_PHOTO_BATCH") == "1" {
		time.Sleep(30 * time.Second)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPhotoSpecialBatchCancellation$")
	cmd.Env = append(os.Environ(), "PHOTOPRISM_TEST_BLOCK_PHOTO_BATCH=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := photoSpecialWorker{cmd: cmd, in: in, enc: json.NewEncoder(in), dec: json.NewDecoder(out)}
	defer w.close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	raw := json.RawMessage(`[["0",["0000000000000000"]]]`)
	_, err = w.score(ctx, "crop", []photoSpecialInput{{raw, raw}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want deadline", err)
	}
}

func TestPhotoSpecialScoring(t *testing.T) {
	if os.Getenv("PHOTOPRISM_TEST_SIMILARITY") == "" {
		t.Skip("requires the similarity runtime")
	}
	var w photoSpecialWorker
	defer w.close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first := json.RawMessage(`[["0",["0000000000000000","0000000000000000","ffffffffffffffff"]]]`)
	second := json.RawMessage(`[["0",["0000000000000000"]]]`)
	inputs := []photoSpecialInput{{first, second}, {second, first}, {first, second}}
	rows, err := w.score(ctx, "crop", inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || math.Abs(rows[0].Score-200.0/3) > 1e-12 || math.Abs(rows[1].Score-100.0/3) > 1e-12 || rows[0].Detail != "0 / 0" || rows[0].Native != 2.0/3 || rows[0] != rows[2] {
		t.Fatalf("directional crop comparison: %+v", rows)
	}
	if _, err = w.score(ctx, "unsupported", inputs); err == nil {
		t.Fatal("expected unsupported algorithm error")
	}
	if _, err = w.score(ctx, "crop", inputs); err != nil {
		t.Fatal(err)
	}
}
