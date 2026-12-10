package similarity

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Build actual scanner inputs and independently enumerate all possible pairs in
// the engine's original file-ID order. Only temporary synthetic files are used.
const makePhotoScannerOracle = `
import io, itertools, json, os, sys, tempfile
from pathlib import Path
from PIL import Image, ImageDraw
import numpy as np

protocol = os.fdopen(os.dup(1), "w")
os.dup2(2, 1)
engine = {"__name__": "oracle"}
exec(compile(sys.argv[1], "engine.py", "exec"), engine)
rng = np.random.default_rng(330251)
def picture():
    # Low and high-frequency structure gives PDQ valid, asymmetric features.
    arr = rng.integers(0, 256, (30, 36, 3), dtype=np.uint8)
    image = Image.fromarray(arr).resize((384, 320), Image.Resampling.BICUBIC)
    drawer = ImageDraw.Draw(image)
    for _ in range(30):
        x, y, w = int(rng.integers(0, 350)), int(rng.integers(0, 284)), int(rng.integers(4, 36))
        drawer.ellipse((x, y, x+w, y+w), fill=tuple(int(c) for c in rng.integers(0, 256, 3)))
    return image

base = picture()
jpeg = io.BytesIO()
base.save(jpeg, format="JPEG", quality=55)
jpeg.seek(0)
images = [base, base.copy(), base.transpose(Image.Transpose.ROTATE_90),
          base.transpose(Image.Transpose.FLIP_LEFT_RIGHT), base.crop((32, 30, 352, 298)),
          base.resize((121, 87), Image.Resampling.LANCZOS), Image.open(jpeg).convert("RGB"), picture()]
algorithms = sorted(engine["IMAGE"])
data = []
with tempfile.TemporaryDirectory() as tmp:
    for i, image in enumerate(images):
        path = str(Path(tmp) / f"{i}.png")
        image.save(path)
        item = {"kind":"photo", "path":path, "visual":path}
        records = {a:engine["fingerprint"](a, item) for a in algorithms}
        if not all(records.values()):
            raise RuntimeError(f"missing signature for image {i}: {[a for a in records if not records[a]]}")
        # Invert the lexical ordering of displayed photos relative to files.id.
        data.append({"Photo": f"p{7-i}", "File": f"f{i}", "Prints": records})

oracle = {}
for i, j in itertools.combinations(range(len(data)), 2):
    a, b = data[i], data[j]
    oracle[i,j] = {k:engine["compare"](k, a["Prints"][k], b["Prints"][k]) for k in algorithms}
pdq = oracle[0,2]["pdq"]
if pdq[0] < 95 or "rotate" not in pdq[2]:
    raise ValueError(f"missing PDQ rotation fixture: {pdq}")
cases = []
def query(label, limits, quorum):
    pairs = {}
    for (i,j), scores in oracle.items():
        key = "/".join(sorted((data[i]["Photo"], data[j]["Photo"])))
        evidence = []
        for alg,(lo,hi) in sorted(limits.items()):
            score,native,detail = scores[alg]
            if lo <= score <= hi:
                evidence.append({"Algorithm":alg, "Score":score, "Native":native, "Detail":detail,
                                 "LeftFile":data[i]["File"], "RightFile":data[j]["File"]})
        if len(evidence) >= quorum:
            pairs[key] = evidence
    cases.append({"Label":label, "Minimum":{k:r[0] for k,r in limits.items()},
                  "Maximum":{k:r[1] for k,r in limits.items()}, "Quorum":quorum, "Pairs":pairs})

for alg in algorithms:
    for lo,hi in [(1,100), (40,90), (90,100)]:
        query(f"{alg}_{lo}_{hi}", {alg:(lo,hi)}, 1)
# An upper bound excludes PDQ's 100% vote for exact copies while retaining
# nearby variants; the other two algorithms can still establish quorum.
query("quorum_2_of_3", {"pdq":(55,99.9), "phash":(45,100), "crop":(15,100)}, 2)
json.dump({"Files":data, "Cases":cases, "PDQRotation":pdq[2]}, protocol, allow_nan=False)
protocol.close()
`

func TestPhotoCatalogScannerOracle(t *testing.T) {
	if os.Getenv("PHOTOPRISM_TEST_SIMILARITY") == "" {
		t.Skip("requires the similarity runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	python := os.Getenv("PHOTOPRISM_SIMILARITY_PYTHON")
	if python == "" {
		python = "/opt/photoprism/similarity/bin/python"
		if _, err := os.Stat(python); err != nil {
			python = "python3"
		}
	}
	cmd := exec.CommandContext(ctx, python, "-c", makePhotoScannerOracle, engine)
	raw, err := cmd.Output()
	if e, ok := err.(*exec.ExitError); ok {
		t.Fatalf("oracle failed: %v: %s", err, e.Stderr)
	} else if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Files []struct {
			Photo, File string
			Prints      map[string]json.RawMessage
		}
		Cases []struct {
			Label            string
			Minimum, Maximum map[string]float64
			Quorum           int
			Pairs            map[string][]Evidence
		}
		PDQRotation string
	}
	if err = json.Unmarshal(raw, &oracle); err != nil {
		t.Fatal(err)
	}
	if len(oracle.Files) != 8 || len(oracle.Files[0].Prints) != 20 || len(oracle.Cases) != 61 {
		t.Fatalf("incomplete oracle corpus: %d files, %d cases", len(oracle.Files), len(oracle.Cases))
	}
	files := make([]photoMatchFile, len(oracle.Files))
	for i, f := range oracle.Files {
		entry := photoMatchFile{ID: uint(i + 1), Item: Item{UID: f.Photo, FileUID: f.File}, Prints: map[string]photoSignature{}}
		for id, raw := range f.Prints {
			sig, ok := decodePhotoSignature(id, raw)
			if !ok {
				t.Fatalf("invalid scanner print %s on %s", id, f.File)
			}
			entry.Prints[id] = sig
		}
		files[i] = entry
	}
	hits := 0
	for _, q := range oracle.Cases {
		t.Run(q.Label, func(t *testing.T) {
			c, err := newPhotoMatchCatalog(files, nil, Filter{Minimum: q.Minimum, Maximum: q.Maximum, Quorum: q.Quorum})
			if err != nil {
				t.Fatal(err)
			}
			defer c.close()
			got := map[string][]Evidence{}
			var pos photoMatchPosition
			for {
				pairs, next, more, err := c.page(ctx, "", pos, 3)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range pairs {
					key := p.Left.UID + "/" + p.Right.UID
					if _, ok := got[key]; ok {
						t.Fatalf("duplicate page result %s", key)
					}
					got[key] = p.Evidence
				}
				if !more {
					break
				}
				if next == pos {
					t.Fatal("cursor repeated")
				}
				pos = next
			}
			if len(got) != len(q.Pairs) {
				t.Errorf("got %d pairs, oracle %d", len(got), len(q.Pairs))
			}
			for k, v := range q.Pairs {
				if !reflect.DeepEqual(got[k], v) {
					t.Errorf("pair %s: got %+v, oracle %+v", k, got[k], v)
				}
			}
			hits += len(got)
			if q.Quorum == 2 {
				votes := map[int]int{}
				for _, p := range got {
					votes[len(p)]++
				}
				if votes[2] == 0 || votes[3] == 0 {
					t.Errorf("fixture must include both quorum sizes: %v", votes)
				}
				t.Logf("quorum results with exactly two/three votes: %d/%d", votes[2], votes[3])
			}
		})
	}
	t.Logf("8 photos, 160 signatures, 560 pairwise algorithm scores, %d returned pairs across %d queries; rotated fixture %s", hits, len(oracle.Cases), strings.TrimPrefix(oracle.PDQRotation, "0 / 0 "))
}
