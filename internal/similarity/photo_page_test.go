package similarity

import (
	"context"
	"testing"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPhotoPageReplacesStaleWinningFile(t *testing.T) {
	conf := config.NewMinimalTestConfig(t.TempDir())
	first := binaryTestFile(1, "p1", "f1", map[string]byte{"dhash": 0})
	first.Item.Name = "missing-preview.heic"
	second := binaryTestFile(2, "p1", "f2", map[string]byte{"dhash": 0})
	other := binaryTestFile(3, "p2", "f3", map[string]byte{"dhash": 0})
	catalog, err := newPhotoMatchCatalog([]photoMatchFile{first, second, other}, nil, Filter{Minimum: map[string]float64{"dhash": 90}, Quorum: 1})
	require.NoError(t, err)
	defer catalog.close()
	sel := photoSelection{catalog: catalog, inputs: preparePhotoInputs(conf, fingerprintVersion()), preview: map[string]bool{"f1": true}, revisions: map[string]string{"f1": "outdated"}, coverage: map[string]*PhotoCoverage{"dhash": {Eligible: 3, Indexed: 3}}, sourceReady: true}
	hits, _, more, err := sel.verifiedPage(context.Background(), "", photoMatchPosition{}, 1)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "f2", hits[0].Left.FileUID)
	require.Equal(t, "f3", hits[0].Right.FileUID)
	require.False(t, more)
	require.Equal(t, PhotoCoverage{Eligible: 3, Indexed: 2, Stale: 1}, *sel.coverage["dhash"])
}
