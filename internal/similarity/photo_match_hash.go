package similarity

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/bits"
	"sort"
)

// Dimensions come from the scanner's serialized fingerprints. BlockMeanHash
// mode 1 writes 121 whole bytes; the scanner includes the padding in its score.
var photoHashWidth = map[string]int{
	"ahash": 64, "dhash": 64, "dhash-v": 64, "phash": 64, "phash-simple": 64,
	"whash": 64, "colorhash": 42, "blockhash": 256, "blockmean-0": 256,
	"blockmean-1": 968, "cv-average": 64, "cv-phash": 64, "marr-hildreth": 576,
	"lib-dct": 64, "lib-mh": 576, "pdq": 256,
}

func isPhotoAlgorithm(id string) bool {
	a, ok := Find(id)
	return ok && a.Kind == "image"
}

type photoSignature struct{ data []byte }

func decodePhotoSignature(id string, raw []byte) (photoSignature, bool) {
	width := photoHashWidth[id]
	if width == 0 {
		if !validPhotoSpecial(id, raw) {
			return photoSignature{}, false
		}
		return photoSignature{raw}, true
	}
	var records [][]json.RawMessage
	if json.Unmarshal(raw, &records) != nil || len(records) != 1 || len(records[0]) != 2 {
		return photoSignature{}, false
	}
	var position string
	var hashes []string
	if json.Unmarshal(records[0][0], &position) != nil || position != "0" ||
		json.Unmarshal(records[0][1], &hashes) != nil || len(hashes) != photoVariants(id) {
		return photoSignature{}, false
	}
	stride := (width + 7) / 8
	data := make([]byte, len(hashes)*stride)
	for i, h := range hashes {
		if len(h) != (width+3)/4 {
			return photoSignature{}, false
		}
		if len(h)%2 == 1 {
			h = "0" + h
		}
		if _, err := hex.Decode(data[i*stride:(i+1)*stride], []byte(h)); err != nil {
			return photoSignature{}, false
		}
	}
	return unpackPhotoSignature(id, data)
}

func photoVariants(id string) int {
	if id == "pdq" {
		return 8
	}
	return 1
}

func packPhotoSignature(s photoSignature) []byte { return s.data }

func unpackPhotoSignature(id string, packed []byte) (photoSignature, bool) {
	w := photoHashWidth[id]
	switch {
	case w == 0:
		if !validPhotoSpecial(id, packed) {
			return photoSignature{}, false
		}
	case len(packed) != (w+7)/8*photoVariants(id):
		return photoSignature{}, false
	case id == "colorhash" && packed[0] > 3:
		return photoSignature{}, false
	}
	return photoSignature{packed}, true
}

var photoTransformDetails = [...]string{"0 / 0 original", "0 / 0 rotate 90", "0 / 0 rotate 180", "0 / 0 rotate 270", "0 / 0 reflect X", "0 / 0 reflect Y", "0 / 0 reflect diagonal", "0 / 0 reflect antidiagonal"}

func photoDistance(a, b []byte) int {
	d := 0
	for len(b) >= 8 {
		d += bits.OnesCount64(binary.LittleEndian.Uint64(a) ^ binary.LittleEndian.Uint64(b))
		a, b = a[8:], b[8:]
	}
	for i, v := range b {
		d += bits.OnesCount8(a[i] ^ v)
	}
	return d
}

// Keep the scanner's floating point operation order at fractional boundaries.
func photoScore(width, distance int) float64 { return 100 * (1 - float64(distance)/float64(width)) }

func photoRadius(width int, minimum float64) int {
	return sort.Search(width+1, func(i int) bool { return photoScore(width, i) < minimum }) - 1
}

func scoreBinaryPhoto(id string, left, right photoSignature) (score, native float64, detail string) {
	width := photoHashWidth[id]
	stride := (width + 7) / 8
	base := right.data[:stride]
	best, variant := width+1, 0
	for start := 0; start < len(left.data); start += stride {
		d := photoDistance(left.data[start:start+stride], base)
		if d < best {
			best, variant = d, start/stride
		}
		if best == 0 {
			break
		}
	}
	score = photoScore(width, best)
	detail = "0 / 0"
	if id == "pdq" {
		detail = photoTransformDetails[variant]
	}
	return score, float64(best), detail
}
