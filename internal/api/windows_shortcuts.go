package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/photoprism/photoprism/internal/auth/acl"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"github.com/photoprism/photoprism/internal/mutex"
	"github.com/photoprism/photoprism/internal/photoprism/get"
	"github.com/photoprism/photoprism/internal/similarity"
	"github.com/photoprism/photoprism/pkg/i18n"
)

const shortcutBatch = 32

type shortcutSummary struct {
	Processed, Replaced, Skipped int
	Bytes                        int64
	Reasons                      map[string]int
}

type shortcutPlan struct {
	sync.Mutex
	session string
	expires time.Time
	copies  []similarity.ShortcutCopy
	bytes   int64
	result  shortcutSummary
	checked []similarity.ShortcutResult
}

var shortcutPlans = struct {
	sync.Mutex
	plans map[string]*shortcutPlan
}{plans: make(map[string]*shortcutPlan)}

func shortcutAccess(c *gin.Context) *entity.Session {
	s := Auth(c, acl.ResourceFiles, acl.ActionDelete)
	if s.Abort(c) {
		return nil
	}
	if s.Denies(acl.ResourceFiles, acl.ActionManage) || !search.PhotoSessionSeesEverything(s) {
		c.AbortWithStatus(http.StatusForbidden)
		return nil
	}
	if get.Config().ReadOnly() {
		Abort(c, http.StatusForbidden, i18n.ErrReadOnly)
		return nil
	}
	if featureDelete.Disabled(c, s) {
		return nil
	}
	return s
}

func getShortcutPlan(token, session string) *shortcutPlan {
	shortcutPlans.Lock()
	defer shortcutPlans.Unlock()
	plan := shortcutPlans.plans[token]
	if plan != nil && plan.session == session && time.Now().Before(plan.expires) {
		return plan
	}
	return nil
}

func PreviewWindowsShortcuts(c *gin.Context) {
	s := shortcutAccess(c)
	if s == nil {
		return
	}
	var request struct {
		Hash, Token string
		Offset      int
	}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&request); err != nil || request.Offset < 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	conf := get.Config()
	token := request.Token
	plan := getShortcutPlan(token, s.ID)
	if token != "" && plan == nil {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	if plan == nil {
		if !similarity.WindowsShortcutsReady(conf.StoragePath()) {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if request.Hash != "" {
			if _, err := hex.DecodeString(request.Hash); len(request.Hash) != 40 || err != nil {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
		}
		copies, err := similarity.ShortcutCopies(conf.Db().WithContext(c.Request.Context()), request.Hash)
		if err != nil {
			AbortUnexpectedError(c)
			return
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			AbortUnexpectedError(c)
			return
		}
		token = hex.EncodeToString(nonce[:])
		plan = &shortcutPlan{session: s.ID, expires: time.Now().Add(time.Hour), copies: copies}
		plan.result.Reasons = make(map[string]int)
		for _, copy := range copies {
			plan.bytes += max(copy.Bytes, 0)
		}
		shortcutPlans.Lock()
		for key, old := range shortcutPlans.plans {
			if time.Now().After(old.expires) || old.session == s.ID {
				delete(shortcutPlans.plans, key)
			}
		}
		if len(shortcutPlans.plans) >= 8 {
			shortcutPlans.Unlock()
			c.AbortWithStatus(http.StatusTooManyRequests)
			return
		}
		shortcutPlans.plans[token] = plan
		shortcutPlans.Unlock()
	}
	offset := min(request.Offset, len(plan.copies))
	c.JSON(http.StatusOK, gin.H{
		"Token": token, "Total": len(plan.copies), "Bytes": plan.bytes,
		"Items": plan.copies[offset:min(offset+25, len(plan.copies))],
	})
}

func ApplyWindowsShortcuts(c *gin.Context) {
	s := shortcutAccess(c)
	if s == nil {
		return
	}
	var request struct {
		Token  string
		Offset int
	}
	LimitRequestBodyBytes(c, MaxMutationRequestBytes)
	if err := c.ShouldBindJSON(&request); err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	plan := getShortcutPlan(request.Token, s.ID)
	if plan == nil || !plan.TryLock() {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	defer plan.Unlock()
	now := plan.result.Processed
	if request.Offset < 0 || request.Offset > now {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	if request.Offset < now || now == len(plan.copies) {
		c.JSON(http.StatusOK, plan.result)
		return
	}
	if err := mutex.IndexWorker.Start(); err != nil {
		c.AbortWithStatus(http.StatusConflict)
		return
	}
	defer mutex.IndexWorker.Stop()

	conf := get.Config()
	batch := plan.copies[now:min(now+shortcutBatch, len(plan.copies))]
	// Complete the confirmed batch even if the browser closes during the operation.
	if plan.checked == nil {
		valid, err := similarity.CurrentShortcutCopies(conf.Db(), batch)
		if err != nil {
			AbortUnexpectedError(c)
			return
		}
		pending := make([]similarity.ShortcutCopy, 0, len(batch))
		for i, copy := range batch {
			if valid[i] {
				pending = append(pending, copy)
			}
		}
		var results []similarity.ShortcutResult
		if len(pending) != 0 {
			results, err = similarity.ReplaceShortcutCopies(context.WithoutCancel(c.Request.Context()), conf.StoragePath(), pending)
			if err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
		}
		plan.checked = make([]similarity.ShortcutResult, len(batch))
		for i := range batch {
			if valid[i] {
				plan.checked[i], results = results[0], results[1:]
			} else {
				plan.checked[i] = similarity.ShortcutResult{Status: "skipped", Reason: "catalog_changed"}
			}
		}
	}
	for i, outcome := range plan.checked {
		if outcome.Status != "replaced" {
			continue
		}
		copy := batch[i]
		if err := conf.Db().Where("file_root = ? AND file_name = ? AND file_hash = ?",
			entity.RootOriginals, copy.Copy, copy.Hash).Delete(&entity.Duplicate{}).Error; err != nil {
			AbortUnexpectedError(c)
			return
		}
	}
	for _, outcome := range plan.checked {
		if outcome.Status == "replaced" {
			plan.result.Replaced++
			plan.result.Bytes += outcome.Bytes
		} else {
			plan.result.Skipped++
			plan.result.Reasons[outcome.Reason]++
		}
	}
	plan.checked = nil
	plan.result.Processed += len(batch)
	c.JSON(http.StatusOK, plan.result)
}
