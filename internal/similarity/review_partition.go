package similarity

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/entity"
)

type ReviewPart struct {
	Selected []string
	Stack    bool
}

func separable(a, b Item, centers map[string]string) bool {
	return a.Kind == "photo" && b.Kind == "photo" && a.UID != b.UID &&
		a.Hash != "" && b.Hash != "" && a.Hash != b.Hash &&
		!(centers[a.UID] != "" && centers[a.UID] == centers[b.UID])
}

func canMarkDistinct(items []Item, centers map[string]string) bool {
	if len(items) < 2 {
		return false
	}
	hashes := make(map[string]bool, len(items))
	stacks := make(map[string]bool)
	for _, item := range items {
		root := centers[item.UID]
		if item.Kind != "photo" || item.Hash == "" || hashes[item.Hash] || root != "" && stacks[root] {
			return false
		}
		hashes[item.Hash] = true
		stacks[root] = true
	}
	return true
}

func distinctEdges(items []Item) []pair {
	var edges []pair
	for i, a := range items {
		for _, b := range items[i+1:] {
			edges = append(edges, findingPairKey(a, b))
		}
	}
	return edges
}

func reviewPartition(tx *gorm.DB, session *entity.Session, request ReviewRequest, finding reviewFinding) (result ReviewResult, err error) {
	if len(request.Parts) < 2 {
		return result, errors.New("assign photos to at least two subgroups")
	}
	if request.Action != "" && request.Action != reviewPartitionAction {
		return result, errors.New("invalid subgroup action")
	}
	byUID := make(map[string]Item, len(finding.items))
	for _, item := range finding.items {
		if item.Kind == "photo" {
			byUID[item.UID] = item
		}
	}
	assigned := make(map[string]bool, len(byUID))
	parts := make([][]Item, len(request.Parts))
	var fileIDs []string
	var cross []pair
	for i, part := range request.Parts {
		if len(part.Selected) == 0 || part.Stack && len(part.Selected) < 2 {
			return result, errors.New("a stack requires at least two photos")
		}
		for _, uid := range part.Selected {
			item, available := byUID[uid]
			if !available || assigned[uid] {
				return result, errors.New("a photo must be assigned to exactly one subgroup")
			}
			assigned[uid] = true
			fileIDs = append(fileIDs, item.FileUID)
			parts[i] = append(parts[i], item)
			for _, other := range parts[:i] {
				for _, peer := range other {
					if !separable(item, peer, finding.centers) {
						return result, errors.New("photos with identical bytes or in the same saved stack belong in one subgroup")
					}
					cross = append(cross, findingPairKey(item, peer))
				}
			}
		}
		if part.Stack {
			if _, compatible := reviewStackRoot(parts[i], finding.centers); !compatible {
				return result, errors.New("a subgroup joins different existing stacks")
			}
			result.StackCount++
		}
	}
	captures, err := loadReviewCaptures(tx, session, fileIDs, request.Action != "")
	if err != nil {
		return result, err
	}
	state := make(map[string]string, len(captures))
	for _, capture := range captures {
		state[capture.PhotoUID] = finding.centers[capture.PhotoUID]
	}
	revision, _ := json.Marshal([]any{finding.version, request.Parts, captures, state})
	result.Revision = fmt.Sprintf("%x", sha256.Sum256(revision))
	result.DistinctCount = len(cross)
	if request.Action == "" {
		return result, nil
	}
	if request.Revision != result.Revision {
		return result, errors.New("the subgroup preview has changed")
	}
	for i, part := range request.Parts {
		if part.Stack {
			if err := saveReviewedStack(tx, session, parts[i], "", finding.centers); err != nil {
				return result, err
			}
		}
	}
	// Check persisted stack memberships after creating the chosen subgroups.
	// An error rolls back both the stacks and the distinct-photo decisions.
	return result, markDistinctPhotos(tx, session, cross)
}

func reviewPhotoUIDs(items []Item) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.UID)
	}
	slices.Sort(ids)
	return ids
}
