package similarity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// The optional MariaDB triggers advance these tokens in the same transaction
// as a change. Published match generations are immutable. Only their pointer
// in similarity_scans must be tracked.
func similarityReadEpoch(db *gorm.DB, prints bool, ids ...string) (string, bool) {
	if os.Getenv("PHOTOPRISM_SIMILARITY_READ_CACHE") != "true" || db.Dialector.Name() != "mysql" {
		return "", false
	}
	scopes := []string{"ready", "files", "photos"}
	if prints {
		for _, id := range ids {
			scopes = append(scopes, "print:"+id)
		}
	} else {
		scopes = append(scopes, "similarity_scans", "duplicates", "similarity_stack_members", "similarity_distinct_pairs", "similarity_review_decisions")
	}
	return readRevisionTokens(db, scopes)
}

func readRevisionTokens(db *gorm.DB, scopes []string) (string, bool) {
	if os.Getenv("PHOTOPRISM_SIMILARITY_READ_CACHE") != "true" || db.Dialector.Name() != "mysql" {
		return "", false
	}
	var token sql.NullString
	err := db.Raw("SELECT IF(COUNT(CASE WHEN scope='ready' THEN 1 END)=1, GROUP_CONCAT(CONCAT(scope,':',revision) ORDER BY scope SEPARATOR ','), NULL) FROM similarity_read_revisions WHERE scope IN ?", scopes).Row().Scan(&token)
	return token.String, err == nil && token.Valid && len(token.String) < 1024
}

type groupCacheKey struct {
	pool                *sql.DB
	owner, epoch, query string
}

func groupKey(db *gorm.DB, s *entity.Session, f Filter) (groupCacheKey, bool) {
	if s == nil || !search.PhotoSessionSeesEverything(s) {
		return groupCacheKey{}, false
	}
	for id := range f.Minimum {
		if a, ok := Find(id); ok && a.Kind == "photo-in-video" {
			return groupCacheKey{}, false
		}
	}
	pool, err := db.DB()
	if err != nil {
		return groupCacheKey{}, false
	}
	token, ok := similarityReadEpoch(db, false)
	if !ok {
		return groupCacheKey{}, false
	}
	f.Offset, f.Count = 0, 0
	data, err := json.Marshal(f)
	return groupCacheKey{pool, reviewOwner(s), token, string(data)}, err == nil
}

type cachedRanking struct {
	key     groupCacheKey
	result  Result
	expires time.Time
	bytes   int
}

const rankingBudget = 112 << 20

var rankings struct {
	sync.Mutex
	entries []cachedRanking
	flights singleflight.Group
}

func cachedRankingFor(key groupCacheKey) (Result, bool) {
	rankings.Lock()
	defer rankings.Unlock()
	for i, r := range rankings.entries {
		if r.key == key && time.Now().Before(r.expires) {
			copy(rankings.entries[1:i+1], rankings.entries[:i])
			rankings.entries[0] = r
			return r.result, true
		}
	}
	return Result{}, false
}

func saveRanking(key groupCacheKey, res Result) {
	size := 512
	for i, g := range res.Groups {
		// Avoid retaining the capacity of a large neighborhood after ranking.
		res.Groups[i].Members = slices.Clip(slices.Clone(g.Members))
		size += 512 + len(g.Center.Name)
		for _, m := range g.Members {
			size += 512 + len(m.Name) + len(m.Evidence)*256
			for _, e := range m.Evidence {
				size += len(e.Detail) + len(e.Files)*64
			}
		}
	}
	if size > rankingBudget {
		return
	}
	now := time.Now()
	rankings.Lock()
	defer rankings.Unlock()
	next := []cachedRanking{{key, res, now.Add(10 * time.Minute), size}}
	for _, old := range rankings.entries {
		if old.key == key || !now.Before(old.expires) || (old.key.pool == key.pool && old.key.epoch != key.epoch) {
			continue
		}
		if len(next) >= 12 || size+old.bytes > rankingBudget {
			break
		}
		next = append(next, old)
		size += old.bytes
	}
	rankings.entries = next
}

func resultPage(r Result, f Filter) Result {
	count := f.Count
	if count == 0 {
		count = 100
	}
	start := min(f.Offset, len(r.Groups))
	end := start + min(count, len(r.Groups)-start)
	r.Groups = r.Groups[start:end:end]
	return r
}

// CachedGroups serves immutable pages to unrestricted readers only. Write
// paths use Groups inside their own transaction and recheck every decision.
func CachedGroups(db *gorm.DB, s *entity.Session, f Filter) (Result, error) {
	f = f.exactSHA1()
	if err := f.Validate(); err != nil {
		return Result{}, err
	}
	key, ok := groupKey(db, s, f)
	if !ok {
		return Groups(db, s, f)
	}
	if r, hit := cachedRankingFor(key); hit {
		return resultPage(r, f), nil
	}
	ctx := db.Statement.Context
	// Coalesce identical concurrent misses without tying another reader to
	// the first caller's cancellation. Bound background work on abandoned pages.
	flight := fmt.Sprintf("%p:%x", key.pool, sha256.Sum256([]byte(key.owner+"\x00"+key.epoch+"\x00"+key.query)))
	ch := rankings.flights.DoChan(flight, func() (any, error) {
		if r, hit := cachedRankingFor(key); hit {
			return r, nil
		}
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()
		handle := db.WithContext(readCtx)
		result, err := groups(handle, s, f, true)
		if err == nil {
			if after, ok := similarityReadEpoch(handle, false); ok && after == key.epoch {
				saveRanking(key, result)
			}
		}
		return result, err
	})
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case out := <-ch:
		if out.Err != nil {
			return Result{}, out.Err
		}
		return resultPage(out.Val.(Result), f), nil
	}
}

func cachedReviewGroup(db *gorm.DB, s *entity.Session, f Filter, version string) (Group, bool) {
	f = f.exactSHA1()
	if f.Validate() != nil {
		return Group{}, false
	}
	key, ok := groupKey(db, s, f)
	if !ok {
		return Group{}, false
	}
	if r, hit := cachedRankingFor(key); hit {
		for _, g := range resultPage(r, f).Groups {
			if g.Version == version {
				return g, true
			}
		}
	}
	return Group{}, false
}

var availabilityCache struct {
	sync.Mutex
	key     groupCacheKey
	entries map[string][]string
	expires time.Time
}

// CachedGroupAlgorithms reuses successful presence checks for the full library.
func CachedGroupAlgorithms(db *gorm.DB, s *entity.Session, kind string) ([]string, error) {
	key, ok := groupKey(db, s, Filter{})
	if !ok {
		return GroupAlgorithms(db, s, kind)
	}
	availabilityCache.Lock()
	defer availabilityCache.Unlock()
	if availabilityCache.key != key || !time.Now().Before(availabilityCache.expires) {
		availabilityCache.key = key
		availabilityCache.entries = make(map[string][]string)
		availabilityCache.expires = time.Now().Add(5 * time.Minute)
	}
	if ids, hit := availabilityCache.entries[kind]; hit {
		return ids, nil
	}
	ids, err := GroupAlgorithms(db, s, kind)
	if err == nil {
		availabilityCache.entries[kind] = ids
	}
	return ids, err
}
