package similarity

import (
	"context"
	"fmt"
	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/rnd"
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCompareFiltersAndStack(t *testing.T) {
	ctx := context.Background()
	conf := config.NewIsolatedTestConfig("comparison", t.TempDir(), true)
	conf.RegisterDb()
	require.NoError(t, conf.MigrateDb(false, nil))
	t.Cleanup(func() { _ = conf.CloseDb() })
	db := conf.Db()
	photos := make([]entity.Photo, 4)
	for i := range photos {
		photos[i] = entity.Photo{PhotoUID: rnd.GenerateUID('p'), PhotoType: "image"}
		if i == 3 {
			photos[i].PhotoType = "video"
		}
		require.NoError(t, db.Create(&photos[i]).Error)
	}
	var files []entity.File
	var revision []string
	for i, parent := range []int{0, 0, 1, 2, 3} {
		p := photos[parent]
		hash := fmt.Sprintf("%040x", i+1)
		file := entity.File{FileUID: rnd.GenerateUID('f'), PhotoID: p.ID, PhotoUID: p.PhotoUID, FileName: fmt.Sprintf("%d.dat", i), FileHash: hash, FileRoot: entity.RootOriginals, MediaType: p.PhotoType, FilePrimary: i != 1}
		require.NoError(t, db.Create(&file).Error)
		files = append(files, file)
		rev := inputRevision(fingerprintVersion()+hash, "", "")
		revision = append(revision, rev)
		data := []byte(`[["0",["0000000000000000"]]]`)
		if i == 4 {
			data = []byte(`[["0",["0000000000000000"]],["1",["000000000000001f"]],["2",["000000000000001f"]]]`)
		}
		require.NoError(t, db.Create(&entity.SimilarityPrint{Algorithm: "dhash", FileUID: file.FileUID, Revision: rev, Data: data}).Error)
	}
	max95 := 95.
	q := PairQuery{Minimum: 85, Maximum: &max95, Count: 1}
	page, err := SearchPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.Empty(t, page.Pairs)
	q.Maximum = nil
	q.Stack = "stacked"
	page, err = SearchPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.Len(t, page.Pairs, 1)
	require.True(t, page.Pairs[0].Stacked)
	require.Equal(t, page.Pairs[0].Left.UID, page.Pairs[0].Right.UID)
	q.Stack = "unstacked"
	q.FileUID = files[0].FileUID
	req := PairStackRequest{Filter: q, Left: files[0].FileUID, Right: files[2].FileUID, LeftHash: files[0].FileHash, RightHash: files[2].FileHash, Preferred: photos[0].PhotoUID}
	req.Filter.Maximum = &max95
	require.Error(t, StackPair(ctx, conf, nil, req))
	req.Filter.Maximum = nil
	require.NoError(t, StackPair(ctx, conf, nil, req))
	require.Error(t, StackPair(ctx, conf, nil, req))
	q.FileUID = ""
	q.Stack = "stacked"
	page, err = SearchPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.NotEmpty(t, page.Next)
	q.Cursor = page.Next
	page, err = SearchPairs(ctx, conf, nil, q)
	require.NoError(t, err)
	require.Len(t, page.Pairs, 1)
	require.Equal(t, page.Pairs[0].Left.UID, page.Pairs[0].Right.UID)
	require.Empty(t, page.Next)
	q.Maximum = &max95
	_, err = SearchPairs(ctx, conf, nil, q)
	require.ErrorIs(t, err, ErrPairCursor)
	// A native pair and a saved pair pass the same stacked-only filter.
	require.NoError(t, db.Create(&entity.SimilarityScan{Algorithm: "ahash", Generation: "still", Minimum: 80}).Error)
	for _, ids := range [][2]int{{0, 1}, {0, 2}, {0, 3}} {
		a, b := files[ids[0]], files[ids[1]]
		require.NoError(t, db.Create(&entity.SimilarityMatch{Algorithm: "ahash", Generation: "still", LeftUID: a.FileUID, RightUID: b.FileUID, LeftHash: a.FileHash, RightHash: b.FileHash, Inputs: pairInputs(revision[ids[0]], revision[ids[1]]), Score: 95}).Error)
	}
	still := Filter{Minimum: map[string]float64{"ahash": 90}, Quorum: 1, Stack: "stacked"}
	already, err := Groups(db, nil, still)
	require.NoError(t, err)
	require.Len(t, already.Groups, 2)
	for _, g := range already.Groups {
		require.True(t, g.Stacked)
	}
	still.Stack = "unstacked"
	possible, err := Groups(db, nil, still)
	require.NoError(t, err)
	require.Len(t, possible.Groups, 1)
	group := possible.Groups[0]
	require.Error(t, Apply(db, nil, still, []string{group.Version}))
	// An individual action may confirm current evidence on a partial scan; a changed range rejects it.
	still.Maximum = map[string]float64{"ahash": 94}
	require.Error(t, ApplyOne(db, nil, still, group.Version, nil, 1))
	still.Maximum["ahash"] = 95
	require.NoError(t, ApplyOne(db, nil, still, group.Version, map[string]string{group.Version: photos[0].PhotoUID}, 1))
	alg := "dhash-photo-in-video"
	require.NoError(t, db.Create(&entity.SimilarityScan{Algorithm: alg, Generation: "cmp", Manifest: "ready", Minimum: 80}).Error)
	m := entity.SimilarityMatch{Algorithm: alg, Generation: "cmp", LeftUID: files[4].FileUID, RightUID: files[0].FileUID, LeftHash: files[4].FileHash, RightHash: files[0].FileHash, Inputs: pairInputs(revision[4], revision[0]), Score: 100}
	require.NoError(t, db.Create(&m).Error)
	filter := Filter{Minimum: map[string]float64{alg: 85}, Maximum: map[string]float64{alg: 95}, Quorum: 1}
	result, err := Groups(db, nil, filter)
	require.NoError(t, err)
	require.Len(t, result.Groups, 1)
	require.Equal(t, 92.1875, result.Groups[0].Members[0].Evidence[0].Score)
	fq := FrameQuery{Left: m.LeftUID, Right: m.RightUID, Algorithm: alg, Minimum: 85, Maximum: 95, Count: 1}
	frames, err := ComparisonFrames(db, nil, fq)
	require.NoError(t, err)
	require.Equal(t, 2, frames.Total)
	require.Len(t, frames.Hits, 1)
	require.Equal(t, 1, frames.Hits[0].Left)
	fq.Offset = 1
	frames, err = ComparisonFrames(db, nil, fq)
	require.NoError(t, err)
	require.Equal(t, 2, frames.Hits[0].Left)
	require.Error(t, ApplyOne(db, nil, filter, result.Groups[0].Version, nil, 1))
	require.NoError(t, db.Model(&entity.SimilarityPrint{}).Where("algorithm=? AND file_uid=?", "dhash", m.LeftUID).Update("revision", "obsolete").Error)
	frames, err = ComparisonFrames(db, nil, fq)
	require.NoError(t, err)
	require.True(t, frames.Partial)
}

func TestAlignedFrameEvidence(t *testing.T) {
	r := frameReviewer{}
	require.NoError(t, r.start(context.Background()))
	defer r.close()
	code := "0000000000000000000000000000000000000000000000000000000000000000"
	records := func(times ...string) [][]any {
		var out [][]any
		for _, s := range times {
			out = append(out, []any{s, []string{code}})
		}
		return out
	}
	require.NoError(t, r.enc.Encode(map[string]any{"Algorithm": "vpdq", "Minimum": 80, "Maximum": 100, "Offset": 0, "Count": 10, "Alignment": 3, "Left": records("0", "1"), "Right": records("2", "3", "4")}))
	var page FramePage
	require.NoError(t, r.dec.Decode(&page))
	require.Equal(t, 2, page.Total)
	require.Equal(t, 3, page.Hits[0].Right)
	require.Equal(t, 4, page.Hits[1].Right)
}

func TestSampledFramePTS(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	video := filepath.Join(dir, "vfr.mkv")
	cmd := exec.Command(bin, "-v", "error", "-f", "lavfi", "-i", "testsrc2=rate=5:size=96x64:duration=4", "-vf", "select='not(eq(n,7))'", "-fps_mode", "vfr", "-c:v", "ffv1", video)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	dest := filepath.Join(dir, "chunk")
	require.NoError(t, renderChunk(context.Background(), bin, video, dest, 0))
	sec, err := sampleTime(dest, 1)
	require.NoError(t, err)
	require.InDelta(t, 1.2, sec, 0.001)
	// Compare decoded pixels with the exact same sampling command used for fingerprints.
	ref := filepath.Join(dir, "ref-%08d.jpg")
	cmd = exec.Command(bin, "-loglevel", "error", "-i", video, "-map", "0:V:0", "-vf", "fps=1,scale=512:512:force_original_aspect_ratio=decrease", ref)
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	expected, err := os.ReadFile(filepath.Join(dir, "ref-00000002.jpg"))
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(dest, "00000001.jpg"))
	require.NoError(t, err)
	require.Equal(t, expected, got)
}
