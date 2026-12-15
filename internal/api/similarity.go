package api

import (
	"errors"
	"net/http"
	"os"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/photoprism/photoprism/internal/auth/acl"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"github.com/photoprism/photoprism/internal/photoprism/get"
	"github.com/photoprism/photoprism/internal/similarity"
)

// Similarity registers scan, review and stack operations for the library.
func Similarity(router *gin.RouterGroup) {
	if os.Getenv("PHOTOPRISM_SIMILARITY_READ_CACHE") == "true" {
		go similarity.WarmGroupInputs(get.Config().Db())
	}
	group := router.Group("/similarity")
	group.Use(func(c *gin.Context) {
		if !get.Config().Settings().Features.Library {
			AbortFeatureDisabled(c)
			return
		}
		c.Request = c.Request.WithContext(similarity.WithTextReview(c.Request.Context(), get.Config()))
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	group.GET("", SimilarityCatalog)
	group.GET("/algorithms", SimilaritySearchAlgorithms)
	group.POST("/scans/:id", StartSimilarityScan)
	group.DELETE("/scans/:id", CancelSimilarityScan)
	group.POST("/groups", SearchSimilarityGroups)
	group.POST("/review", ReviewSimilarity)
	group.POST("/review/batch", BatchReviewSimilarity)
	group.POST("/duplicates/shortcuts/preview", PreviewWindowsShortcuts)
	group.POST("/duplicates/shortcuts/apply", ApplyWindowsShortcuts)
	group.POST("/pairs/dhash", SearchDHashPairs)
	group.POST("/pairs/photos", SearchPhotoPairs)
	group.GET("/pairs/photos/progress/:id", PhotoPairProgress)
	group.POST("/pairs/photos/stack", StackPhotoPair)
	group.POST("/pairs/photos/stack-all", StackAllPhotoPairs)
	group.POST("/comparison/frames", SimilarityFramePage)
	group.GET("/comparison/frame/:uid/:hash/:sample", SimilarityFrameImage)
	group.POST("/pairs/dhash/stack", StackDHashPair)
	group.POST("/pairs/dhash/stack-all", StackAllDHashPairs)
	group.POST("/stacks/all", StackAllSimilarityGroups)
	group.GET("/stacks", ListSimilarityStacks)
	group.POST("/stacks", ApplySimilarityStacks)
	group.DELETE("/stacks/:uid", UndoSimilarityStack)
}

func StackAllSimilarityGroups(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	var req struct {
		Filter        similarity.Filter
		Confirmations int
	}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&req); err != nil {
		AbortBadRequest(c, err)
		return
	}
	res, err := similarity.StackAllGroups(c.Request.Context(), get.Config().Db(), s, req.Filter, req.Confirmations)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

func StackAllDHashPairs(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	var q similarity.PairQuery
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&q); err != nil {
		AbortBadRequest(c, err)
		return
	}
	res, err := similarity.StackAllPairs(c.Request.Context(), get.Config(), s, q)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

type similarityScanRequest struct {
	Minimum     float64
	Incremental bool
}

// SearchDHashPairs returns a page of direct photo pairs or neighbors of one file.
func SearchDHashPairs(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	q := similarity.PairQuery{Minimum: 90, Count: 25}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&q); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := q.Validate(); err != nil {
		AbortBadRequest(c, err)
		return
	}
	result, err := similarity.SearchPairs(c.Request.Context(), get.Config(), s, q)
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

type similarityStackRequest struct {
	Confirmations int
	Filter        similarity.Filter
	Versions      []string
	Preferred     map[string]string
}

type similarityCatalogResponse struct {
	WindowsShortcuts bool
	Algorithms       []similarity.Algorithm
	Jobs             map[string]similarity.Status
	Settings         []entity.SimilarityScan
}

// SimilarityCatalog returns the available algorithms, scan status and settings.
//
//	@Summary	returns the available algorithms, scan status and settings
//	@Id			SimilarityCatalog
//	@Tags		Library
//	@Produce	json
//	@Success	200					{object}	similarityCatalogResponse
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity [get]
func SimilarityCatalog(c *gin.Context) {
	s := Auth(c, acl.ResourceFiles, acl.ActionManage)
	if s.Abort(c) {
		return
	}
	var settings []entity.SimilarityScan
	if err := get.Config().Db().Find(&settings).Error; err != nil {
		AbortUnexpectedError(c)
		return
	}
	conf := get.Config()
	shortcuts := !conf.ReadOnly() && featureDelete.Enabled() && !s.Denies(acl.ResourceFiles, acl.ActionDelete) &&
		search.PhotoSessionSeesEverything(s) && similarity.WindowsShortcutsReady(conf.StoragePath())
	c.JSON(http.StatusOK, similarityCatalogResponse{
		WindowsShortcuts: shortcuts, Algorithms: similarity.Catalog, Jobs: similarity.Progress(), Settings: settings,
	})
}

// SimilaritySearchAlgorithms lists search inputs visible to this session.
//
//	@Summary Lists algorithms with searchable similarity data
//	@Id SimilaritySearchAlgorithms
//	@Tags Library
//	@Produce json
//	@Param view query string true "Search view" Enums(groups,photos)
//	@Param kind query string false "Media classification for groups" Enums(all,photo,audio,video,photo-in-video)
//	@Param file query string false "Source file UID for direct photo pairs"
//	@Success 200 {array} string
//	@Router /api/v1/similarity/algorithms [get]
func SimilaritySearchAlgorithms(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	conf := get.Config()
	ctx := c.Request.Context()
	var ids []string
	var err error
	switch c.Query("view") {
	case "photos":
		source := c.Query("file")
		if len(source) > 42 {
			AbortBadRequest(c, errors.New("invalid source file"))
			return
		}
		ids, err = similarity.PhotoAlgorithms(ctx, conf, s, source)
	case "groups":
		kind := c.DefaultQuery("kind", "all")
		switch kind {
		case "all", "photo", "video", "audio", "photo-in-video":
		default:
			AbortBadRequest(c, errors.New("invalid media type"))
			return
		}
		ids, err = similarity.CachedGroupAlgorithms(conf.Db().WithContext(ctx), s, kind)
	default:
		AbortBadRequest(c, errors.New("invalid similarity view"))
		return
	}
	if err != nil {
		AbortUnexpectedError(c)
		return
	}
	c.JSON(http.StatusOK, ids)
}

// StartSimilarityScan starts a scan for one algorithm.
//
//	@Summary	starts a scan for one algorithm
//	@Id			StartSimilarityScan
//	@Tags		Library
//	@Produce	json
//	@Accept		json
//	@Param		id					path		string					true	"Algorithm identifier"
//	@Param		settings			body		similarityScanRequest	true	"Minimum score and incremental indexing"
//	@Success	202					{object}	map[string]string
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity/scans/{id} [post]
func StartSimilarityScan(c *gin.Context) {
	s := Auth(c, acl.ResourceFiles, acl.ActionManage)
	if s.Abort(c) {
		return
	}
	var req similarityScanRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&req); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := similarity.Start(get.Config(), c.Param("id"), req.Minimum, req.Incremental); err != nil {
		AbortBadRequest(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"algorithm": c.Param("id")})
}

// CancelSimilarityScan cancels a running scan.
//
//	@Summary	cancels a running scan
//	@Id			CancelSimilarityScan
//	@Tags		Library
//	@Produce	json
//	@Param		id					path		string	true	"Algorithm identifier"
//	@Success	200					{object}	map[string]bool
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity/scans/{id} [delete]
func CancelSimilarityScan(c *gin.Context) {
	s := Auth(c, acl.ResourceFiles, acl.ActionManage)
	if s.Abort(c) {
		return
	}
	similarity.Cancel(c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SearchSimilarityGroups returns ranked groups for the specified thresholds.
//
//	@Summary	returns ranked groups for the specified thresholds
//	@Id			SearchSimilarityGroups
//	@Tags		Library
//	@Produce	json
//	@Accept		json
//	@Param		filter				body		similarity.Filter	true	"Thresholds, confirmation count, type, order and pagination"
//	@Success	200					{object}	similarity.Result
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity/groups [post]
func SearchSimilarityGroups(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	var f similarity.Filter
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&f); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := f.Validate(); err != nil {
		AbortBadRequest(c, err)
		return
	}
	r, err := similarity.CachedGroups(get.Config().Db().WithContext(c.Request.Context()), s, f)
	if err != nil {
		AbortUnexpectedError(c)
		return
	}
	c.JSON(http.StatusOK, r)
}

// ListSimilarityStacks lists saved similarity stacks.
//
//	@Summary	lists saved similarity stacks
//	@Id			ListSimilarityStacks
//	@Tags		Library
//	@Produce	json
//	@Param		offset				query		int	false	"First stack (default 0)"
//	@Param		count				query		int	false	"Stacks to return (default 100, maximum 1000)"
//	@Success	200					{object}	similarity.Result
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity/stacks [get]
func ListSimilarityStacks(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	var page struct {
		Offset int `form:"offset" binding:"min=0"`
		Count  int `form:"count,default=100" binding:"min=1,max=1000"`
	}
	if err := c.ShouldBindQuery(&page); err != nil {
		AbortBadRequest(c, err)
		return
	}
	saved, err := similarity.Saved(get.Config().Db().WithContext(c.Request.Context()), s)
	if err != nil {
		AbortUnexpectedError(c)
		return
	}
	start := min(page.Offset, len(saved))
	c.JSON(http.StatusOK, similarity.Result{Groups: saved[start : start+min(page.Count, len(saved)-start)], Total: len(saved)})
}

// ApplySimilarityStacks saves the groups from a confirmed preview.
//
//	@Summary	saves the groups from a confirmed preview
//	@Id			ApplySimilarityStacks
//	@Tags		Library
//	@Produce	json
//	@Accept		json
//	@Param		preview				body		similarityStackRequest	true	"Previewed groups and thresholds"
//	@Success	200					{object}	map[string]bool
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity/stacks [post]
func ApplySimilarityStacks(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	var req similarityStackRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&req); err != nil {
		AbortBadRequest(c, err)
		return
	}
	var err error
	db := get.Config().Db().WithContext(c.Request.Context())
	if req.Confirmations != 0 {
		if len(req.Versions) != 1 {
			AbortBadRequest(c, errors.New("select one group"))
			return
		}
		err = similarity.ApplyOne(db, s, req.Filter, req.Versions[0], req.Preferred, req.Confirmations)
	} else {
		err = similarity.Apply(db, s, req.Filter, req.Versions, req.Preferred)
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// UndoSimilarityStack removes a saved similarity stack.
//
//	@Summary	removes a saved similarity stack
//	@Id			UndoSimilarityStack
//	@Tags		Library
//	@Produce	json
//	@Param		uid					path		string	true	"Center photo UID"
//	@Success	200					{object}	map[string]bool
//	@Failure	400,401,403,409,500	{object}	i18n.Response
//	@Router		/api/v1/similarity/stacks/{uid} [delete]
func UndoSimilarityStack(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	if err := similarity.Undo(get.Config().Db().WithContext(c.Request.Context()), s, c.Param("uid")); err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func SimilarityFramePage(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	q := similarity.FrameQuery{Maximum: 100, Count: 100}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&q); err != nil {
		AbortBadRequest(c, err)
		return
	}
	page, err := similarity.ComparisonFrames(get.Config().Db().WithContext(c.Request.Context()), s, q)
	if err != nil {
		AbortEntityNotFound(c)
		return
	}
	c.JSON(http.StatusOK, page)
}

func SimilarityFrameImage(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionSearch)
	if s.Abort(c) {
		return
	}
	index, err := strconv.Atoi(c.Param("sample"))
	if err != nil {
		AbortBadRequest(c, err)
		return
	}
	path, at, err := similarity.FrameImage(c.Request.Context(), get.Config(), s, c.Param("uid"), c.Param("hash"), index)
	if err != nil {
		AbortEntityNotFound(c)
		return
	}
	c.Header("X-Frame-Time", strconv.FormatFloat(at, 'f', 9, 64))
	c.File(path)
}

func StackDHashPair(c *gin.Context) {
	s := Auth(c, acl.ResourcePhotos, acl.ActionUpdate)
	if s.Abort(c) {
		return
	}
	var req similarity.PairStackRequest
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&req); err != nil {
		AbortBadRequest(c, err)
		return
	}
	if err := similarity.StackPair(c.Request.Context(), get.Config(), s, req); err != nil {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
