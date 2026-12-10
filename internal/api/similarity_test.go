package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSimilarity exercises library visibility, catalog, query validation and conflict responses.
func TestSimilarity(t *testing.T) {
	app, router, conf := NewApiTest()
	Similarity(router)
	old := conf.Settings().Features.Library
	t.Cleanup(func() { conf.Settings().Features.Library = old })
	conf.Settings().Features.Library = true
	response := PerformRequest(app, "GET", "/api/v1/similarity")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), "chromaprint")
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.Equal(t, http.StatusBadRequest, PerformRequestWithBody(app, "POST", "/api/v1/similarity/groups", `{"Minimum":{"pdq":120},"Quorum":1}`).Code)
	require.Equal(t, http.StatusOK, PerformRequestWithBody(app, "POST", "/api/v1/similarity/groups", `{"Minimum":{"sha1":100},"Quorum":1}`).Code)
	pairs := "/api/v1/similarity/pairs/dhash"
	require.Equal(t, http.StatusBadRequest, PerformRequestWithBody(app, "POST", pairs, `{"Minimum":101}`).Code)
	require.Equal(t, http.StatusOK, PerformRequestWithBody(app, "POST", pairs, `{"Minimum":90.6}`).Code)
	require.Equal(t, http.StatusNotFound, PerformRequestWithBody(app, "POST", pairs, `{"FileUID":"absent"}`).Code)
	require.Equal(t, http.StatusConflict, PerformRequestWithBody(app, "POST", pairs, `{"Cursor":"invalid"}`).Code)
	photos := "/api/v1/similarity/pairs/photos"
	require.Equal(t, http.StatusBadRequest, PerformRequestWithBody(app, "POST", photos, `{"Algorithms":["sha1"]}`).Code)
	require.Equal(t, http.StatusBadRequest, PerformRequestWithBody(app, "POST", photos, `{"Algorithms":["pdq","pdq"]}`).Code)
	require.Equal(t, http.StatusBadRequest, PerformRequestWithBody(app, "POST", photos, `{"Algorithms":["pdq"],"Minimum":{"pdq":91},"Maximum":{"pdq":90}}`).Code)
	res := PerformRequestWithBody(app, "POST", photos, `{"Algorithms":["pdq","phash"],"Quorum":2}`)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), `"Coverage"`)
	require.Equal(t, http.StatusNotFound, PerformRequestWithBody(app, "POST", photos, `{"FileUID":"absent"}`).Code)
	require.Equal(t, http.StatusConflict, PerformRequestWithBody(app, "POST", photos, `{"Cursor":"invalid"}`).Code)
	require.Equal(t, http.StatusNotFound, PerformRequest(app, "GET", photos+"/progress/absent").Code)
	require.Equal(t, http.StatusBadRequest, PerformRequestWithBody(app, "POST", "/api/v1/similarity/scans/unknown", `{"Minimum":90}`).Code)
	require.Equal(t, http.StatusOK, PerformRequest(app, "DELETE", "/api/v1/similarity/scans/pdq").Code)
	require.Equal(t, http.StatusOK, PerformRequest(app, "GET", "/api/v1/similarity/stacks").Code)
	require.Equal(t, http.StatusConflict, PerformRequestWithBody(app, "POST", "/api/v1/similarity/stacks", `{"Filter":{"Minimum":{"sha1":100},"Quorum":1},"Versions":["old"]}`).Code)
	require.Equal(t, http.StatusConflict, PerformRequest(app, "DELETE", "/api/v1/similarity/stacks/missing").Code)
	conf.Settings().Features.Library = false
	require.NotEqual(t, http.StatusOK, PerformRequest(app, "GET", "/api/v1/similarity").Code)
}
