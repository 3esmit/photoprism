package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/photoprism/photoprism/internal/auth/acl"
	"github.com/photoprism/photoprism/internal/photoprism/get"
	"github.com/photoprism/photoprism/internal/similarity"
	"github.com/photoprism/photoprism/pkg/i18n"
)

// ReviewSimilarity previews or applies a decision for a single displayed finding.
func ReviewSimilarity(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	conf := get.Config()
	if conf.ReadOnly() {
		Abort(c, http.StatusForbidden, i18n.ErrReadOnly)
		return
	}
	if featureEdit.Disabled(c, s) {
		return
	}
	var request similarity.ReviewRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&request); err != nil {
		AbortBadRequest(c, err)
		return
	}
	allowAlbum := conf.Settings().Features.Albums && !s.Denies(acl.ResourceAlbums, acl.ActionCreate)
	if request.Action == "sequence" && !allowAlbum {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	result, album, err := similarity.ReviewFinding(c.Request.Context(), conf, s, request, allowAlbum)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if album != nil {
		SaveAlbumYaml(album)
		UpdateClientConfig()
		PublishAlbumEvent(StatusUpdated, album.AlbumUID)
	}
	c.JSON(http.StatusOK, result)
}
