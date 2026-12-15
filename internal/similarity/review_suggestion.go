package similarity

import (
	"errors"

	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/entity"
)

type reviewGroupLookup func(*gorm.DB, *entity.Session, Filter, string) (Group, bool)

// resolveReviewGroup reuses the displayed group for the initial suggestion only.
// Edits, explicit selections and partitions always resolve the live page in tx.
func resolveReviewGroup(tx *gorm.DB, session *entity.Session, request ReviewRequest, lookup reviewGroupLookup) (reviewFinding, error) {
	var group Group
	var cached bool
	if request.Action == "" && request.Selected == nil && request.Parts == nil {
		if err := request.Filter.exactSHA1().Validate(); err != nil {
			return reviewFinding{}, err
		}
		group, cached = lookup(tx, session, *request.Filter, request.Version)
	}
	if !cached {
		group = Group{}
		page, err := Groups(tx, session, *request.Filter)
		if err != nil {
			return reviewFinding{}, err
		}
		for _, g := range page.Groups {
			if g.Version == request.Version {
				group = g
				break
			}
		}
	}
	if group.Version != request.Version {
		return reviewFinding{}, errors.New("the finding has changed")
	}

	finding := membersForReview(group, request.Confirmations)
	finding.cachedSuggestion = cached
	if len(finding.items) == 0 {
		return finding, nil
	}
	// A suggestion only needs memberships for this finding. Saving can also
	// check the stack root and other members outside the displayed group.
	if request.Action == "" {
		tx = tx.Where("photo_uid IN ?", reviewPhotoUIDs(finding.items))
	}
	centers, err := stackCenters(tx)
	finding.centers = centers
	return finding, err
}

// suggestionFilesMatch checks the current, permission-scoped rows before using
// a cached file path or hash for OCR. Captures are ordered by time, not by rank.
func suggestionFilesMatch(items []Item, captures []reviewCapture) bool {
	if len(items) != len(captures) {
		return false
	}
	byFile := make(map[string]Item, len(items))
	for _, item := range items {
		byFile[item.FileUID] = item
	}
	for _, row := range captures {
		item, ok := byFile[row.FileUID]
		if !ok || row.PhotoUID != item.UID || row.FileHash != item.Hash ||
			row.FileName != item.Name || row.FileSize != item.Size || kindOf(row.MediaType) != item.Kind ||
			row.FileWidth != item.Width || row.FileHeight != item.Height {
			return false
		}
		delete(byFile, row.FileUID)
	}
	return len(byFile) == 0
}
