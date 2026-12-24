package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/photoprism/photoprism/internal/auth/acl"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/photoprism/get"
	"github.com/photoprism/photoprism/internal/similarity"
	"github.com/photoprism/photoprism/pkg/i18n"
)

func similarityReviewSession(c *gin.Context) *entity.Session {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return nil
	}
	if get.Config().ReadOnly() {
		Abort(c, http.StatusForbidden, i18n.ErrReadOnly)
		return nil
	}
	if featureEdit.Disabled(c, s) {
		return nil
	}
	return s
}

func similarityReviewAllowsAlbums(s *entity.Session) bool {
	return get.Config().Settings().Features.Albums && !s.Denies(acl.ResourceAlbums, acl.ActionCreate)
}

// ReviewSimilarity previews or applies a decision for a single displayed finding.
func ReviewSimilarity(c *gin.Context) {
	s := similarityReviewSession(c)
	if s == nil {
		return
	}
	var request similarity.ReviewRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&request); err != nil {
		AbortBadRequest(c, err)
		return
	}
	allowAlbum := similarityReviewAllowsAlbums(s)
	if request.Action == "sequence" && !allowAlbum {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	result, album, err := similarity.ReviewFinding(c.Request.Context(), get.Config(), s, request, allowAlbum)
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

// BatchReviewSimilarity applies one explicit action to checked results.
func BatchReviewSimilarity(c *gin.Context) {
	s := similarityReviewSession(c)
	if s == nil {
		return
	}
	var request similarity.BatchReviewRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&request); err != nil {
		AbortBadRequest(c, err)
		return
	}
	allowAlbum := similarityReviewAllowsAlbums(s)
	if request.Action == "sequence" && !allowAlbum {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	result, albums, err := similarity.ReviewBatch(c.Request.Context(), get.Config(), s, request, allowAlbum)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if len(albums) > 0 {
		UpdateClientConfig()
		for _, album := range albums {
			SaveAlbumYaml(album)
			PublishAlbumEvent(StatusUpdated, album.AlbumUID)
		}
	}
	c.JSON(http.StatusOK, result)
}
