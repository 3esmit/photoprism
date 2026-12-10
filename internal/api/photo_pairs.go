package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/photoprism/photoprism/internal/auth/acl"
	"github.com/photoprism/photoprism/internal/photoprism/get"
	"github.com/photoprism/photoprism/internal/similarity"
)

// SearchPhotoPairs returns direct visual evidence for the current session.
// @Summary Search visual photo pairs by inclusive algorithm ranges and quorum
// @Tags Library
// @Accept json
// @Produce json
// @Param query body similarity.PhotoPairQuery true "Algorithms, ranges, quorum, stack state, optional file UID, cursor and page size"
// @Success 200 {object} similarity.PhotoPairPage
// @Failure 400,401,403,404,409,413,500 {object} i18n.Response
// @Router /api/v1/similarity/pairs/photos [post]
func SearchPhotoPairs(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	q := similarity.PhotoPairQuery{Count: 25, Quorum: 1}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&q); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := q.Validate(); err != nil {
		AbortBadRequest(c, err)
		return
	}
	ctx, done, err := similarity.BeginPhotoRequest(c.Request.Context(), s.ID, q.RequestID)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	defer done()
	result, err := similarity.SearchPhotoPairs(ctx, get.Config(), s, q)
	switch {
	case errors.Is(err, similarity.ErrPairCursor):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, similarity.ErrPairSource):
		AbortEntityNotFound(c)
	case err != nil:
		AbortUnexpectedError(c)
	default:
		c.JSON(http.StatusOK, result)
	}
}

// PhotoPairProgress reports the current request's progress to its owner.
// @Summary Read progress of an active photo pair search
// @Tags Library
// @Produce json
// @Param id path string true "Client request identifier"
// @Success 200 {object} similarity.PhotoProgress
// @Failure 401,403,404 {object} i18n.Response
// @Router /api/v1/similarity/pairs/photos/progress/{id} [get]
func PhotoPairProgress(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	p, ok := similarity.PhotoRequestProgress(s.ID, c.Param("id"))
	if !ok {
		AbortEntityNotFound(c)
		return
	}
	c.JSON(http.StatusOK, p)
}

// StackPhotoPair revalidates the displayed review before saving a stack.
// @Summary Stack a reviewed physical file pair
// @Tags Library
// @Accept json
// @Produce json
// @Param review body similarity.PhotoStackRequest true "Reviewed files, version and filters"
// @Success 200 {object} map[string]bool
// @Failure 400,401,403,409,413 {object} i18n.Response
// @Router /api/v1/similarity/pairs/photos/stack [post]
func StackPhotoPair(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	var r similarity.PhotoStackRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&r); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := similarity.StackPhotoPair(c.Request.Context(), get.Config(), s, r); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// StackAllPhotoPairs applies the visible selection across its pages.
// @Summary Stack matching photo pairs across all pages
// @Tags Library
// @Accept json
// @Produce json
// @Param query body similarity.PhotoPairQuery true "Current photo pair filters"
// @Success 200 {object} similarity.PhotoBulkResult
// @Failure 400,401,403,409,413 {object} i18n.Response
// @Router /api/v1/similarity/pairs/photos/stack-all [post]
func StackAllPhotoPairs(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	q := similarity.PhotoPairQuery{Count: 25, Quorum: 1}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&q); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := q.Validate(); err != nil {
		AbortBadRequest(c, err)
		return
	}
	ctx, done, err := similarity.BeginPhotoRequest(c.Request.Context(), s.ID, q.RequestID)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	defer done()
	result, err := similarity.StackAllPhotoPairs(ctx, get.Config(), s, q)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
