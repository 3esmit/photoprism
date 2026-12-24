package similarity

import (
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
)

//go:embed photo_special.py
var photoSpecialScript string

type photoSpecialInput struct{ Left, Right json.RawMessage }
type photoSpecialScore struct {
	Score, Native float64
	Detail        string
}

// validPhotoSpecial accepts original still-image records, using the layout of
// the active extractor. Frame sequences use a different temporal comparator.
func validPhotoSpecial(algorithm string, raw json.RawMessage) bool {
	var records [][]json.RawMessage
	if json.Unmarshal(raw, &records) != nil || len(records) != 1 || len(records[0]) != 2 {
		return false
	}
	var position string
	if json.Unmarshal(records[0][0], &position) != nil || position != "0" {
		return false
	}
	data := records[0][1]
	if algorithm == "radon" {
		// The native Digest contains 40 unsigned byte coefficients. []uint8
		// also accepts a JSON base64 string, so decode as numbers explicitly.
		var values []*int
		if json.Unmarshal(data, &values) != nil || len(values) != 40 {
			return false
		}
		for _, v := range values {
			if v == nil || *v < 0 || *v > 255 {
				return false
			}
		}
		return true
	}
	var hashes []string
	if json.Unmarshal(data, &hashes) != nil || len(hashes) == 0 {
		return false
	}
	var width int
	switch algorithm {
	case "crop":
		width = 16
	case "radial-variance":
		width = 80
	case "color-moment":
		width = 672
	default:
		return false
	}
	if algorithm != "crop" && len(hashes) != 1 {
		return false
	}
	for _, h := range hashes {
		if len(h) != width {
			return false
		}
		b, err := hex.DecodeString(h)
		if err != nil {
			return false
		}
		if algorithm == "color-moment" {
			for i := 0; i < len(b); i += 8 {
				v := math.Float64frombits(binary.NativeEndian.Uint64(b[i : i+8]))
				if math.IsNaN(v) || math.IsInf(v, 0) {
					return false
				}
			}
		}
	}
	return true
}

// A single request uses one worker, including all batches. Subprocess
// cancellation interrupts native OpenCV work as well as JSON reads and writes.
type photoSpecialWorker struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	enc *json.Encoder
	dec *json.Decoder
}

func (w *photoSpecialWorker) start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	python := os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON")
	if python == "" {
		python = "/opt/photoprism/similarity/bin/python"
		if _, err := os.Stat(python); err != nil {
			python = "python3"
		}
	}
	cmd := exec.CommandContext(ctx, python, "-u", "-c", photoSpecialScript, engine)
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
		out.Close()
		return err
	}
	w.cmd, w.in, w.enc, w.dec = cmd, in, json.NewEncoder(in), json.NewDecoder(out)
	return nil
}

func (w *photoSpecialWorker) close() {
	if w.cmd == nil {
		return
	}
	_ = w.in.Close()
	_ = w.cmd.Wait()
	*w = photoSpecialWorker{}
}

func (w *photoSpecialWorker) score(ctx context.Context, algorithm string, inputs []photoSpecialInput) ([]photoSpecialScore, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return []photoSpecialScore{}, nil
	}
	if w.cmd == nil {
		if err := w.start(ctx); err != nil {
			return nil, err
		}
	}
	// Each distinct signature crosses the pipe once per batch, even for
	// one-to-many searches and exact copies. Preserve the scanner's ordering.
	rows := make([]json.RawMessage, 0, len(inputs)+1)
	ids := make(map[string]int, len(inputs)+1)
	id := func(raw json.RawMessage) int {
		if i, ok := ids[string(raw)]; ok {
			return i
		}
		i := len(rows)
		ids[string(raw)] = i
		rows = append(rows, raw)
		return i
	}
	pairs := make([][2]int, len(inputs))
	for i, p := range inputs {
		pairs[i] = [2]int{id(p.Left), id(p.Right)}
	}
	request := struct {
		Algorithm string
		Rows      []json.RawMessage
		Pairs     [][2]int
	}{algorithm, rows, pairs}
	var reply struct {
		Scores []photoSpecialScore
		Error  string
	}
	process := w.cmd.Process
	stop := context.AfterFunc(ctx, func() { _ = process.Kill() })
	defer stop()
	err := w.enc.Encode(request)
	if err == nil {
		err = w.dec.Decode(&reply)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("score %s photo signatures: %w", algorithm, err)
	}
	if reply.Error != "" {
		return nil, fmt.Errorf("%s comparator: %s", algorithm, reply.Error)
	}
	if len(reply.Scores) != len(inputs) {
		return nil, errors.New("photo comparator returned an incomplete batch")
	}
	return reply.Scores, nil
}
