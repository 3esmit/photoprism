package similarity

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/internal/entity/search"
)

const (
	reviewStack           = "stack"
	reviewSequence        = "sequence"
	reviewIgnore          = "ignore"
	reviewDistinct        = "distinct"
	reviewPartitionAction = "partition"
)

type ReviewRequest struct {
	Listing                     bool
	Filter                      *Filter
	Pair                        *PhotoStackRequest
	Version                     string
	Confirmations               int
	Selected                    []string
	Parts                       []ReviewPart
	Action, Revision, Preferred string
}

type captureDetail struct {
	FileUID, FileCodec, FileColorProfile string
	TakenAt                              time.Time
	PhotoFocalLength, PhotoIso           int
	PhotoFNumber                         float32
}

type ReviewResult struct {
	Captures                                         []captureDetail `json:",omitempty"`
	PreferredUID, StackCenter                        string          `json:",omitempty"`
	Text                                             *TextReview     `json:",omitempty"`
	Eligible, Selected                               []string
	Default, Reason, Revision                        string
	CanStack, CanSequence, CanDistinct, CanPartition bool
	PartitionEligible                                []string
	StackCount, DistinctCount                        int
	AlbumUID                                         string
}

func reviewOwner(s *entity.Session) string {
	if s == nil {
		return ""
	}
	return s.UserUID
}

func findingPairKey(a, b Item) pair {
	left, right := a.UID, b.UID
	if left == right {
		left, right = a.FileUID, b.FileUID
	}
	if left > right {
		left, right = right, left
	}
	return pair{left, right}
}

func reviewDecisions(db *gorm.DB, s *entity.Session, includeIgnored bool) (map[pair]bool, error) {
	var rows []entity.SimilarityReviewDecision
	query := db.Where("owner = ?", reviewOwner(s))
	if includeIgnored {
		query = query.Where("album_uid <> ''")
	}
	err := query.Find(&rows).Error
	result := make(map[pair]bool, len(rows))
	for _, row := range rows {
		result[pair{row.LeftUID, row.RightUID}] = true
	}
	return result, err
}

type reviewFinding struct {
	version           string
	items             []Item
	edges             []pair
	cachedSuggestion  bool
	perceptual        bool
	centers           map[string]string
	perceptualMembers map[string]bool
}

type reviewCapture struct {
	FileUID, PhotoUID, FileHash, TakenSrc, CameraSerial                string
	FileName, MediaType                                                string `json:"-"`
	FileSize                                                           int64  `json:"-"`
	FileCodec, FileColorProfile                                        string
	FileWidth, FileHeight, FileOrientation, PhotoFocalLength, PhotoIso int
	CameraID, LensID                                                   uint
	PhotoFNumber                                                       float32
	TakenAt, TakenAtLocal                                              time.Time
}

func (c reviewCapture) hasCaptureMetadata() bool {
	return (c.TakenSrc == entity.SrcMeta || c.TakenSrc == entity.SrcXmp) &&
		!c.TakenAt.IsZero() && c.CameraID > 1 && c.FileWidth > 0 && c.FileHeight > 0 &&
		(c.PhotoFocalLength > 0 || c.PhotoFNumber > 0 || c.PhotoIso > 0)
}

func inferReview(captures []reviewCapture, perceptual bool) (action, reason string) {
	if !perceptual {
		return reviewStack, "no_perceptual_match"
	}
	first := captures[0]
	hashes := make(map[string]bool, len(captures))
	for i, capture := range captures {
		if capture.FileHash == "" || hashes[capture.FileHash] {
			return reviewStack, "same_hash"
		}
		hashes[capture.FileHash] = true
		if capture.FileWidth != first.FileWidth || capture.FileHeight != first.FileHeight ||
			capture.FileOrientation != first.FileOrientation {
			return reviewStack, "different_dimensions"
		}
		if !strings.EqualFold(capture.FileCodec, first.FileCodec) ||
			!strings.EqualFold(capture.FileColorProfile, first.FileColorProfile) {
			return reviewStack, "different_profile"
		}
		if !capture.hasCaptureMetadata() {
			return reviewStack, "missing_metadata"
		}
		if capture.CameraID != first.CameraID || capture.LensID != first.LensID ||
			capture.CameraSerial != "" && first.CameraSerial != "" && capture.CameraSerial != first.CameraSerial ||
			capture.PhotoFocalLength != first.PhotoFocalLength ||
			math.Abs(float64(capture.PhotoFNumber-first.PhotoFNumber)) > .15 {
			return reviewStack, "different_camera"
		}
		// Exposure and ISO can vary as the camera meters successive frames.
		if capture.TakenAt.Sub(first.TakenAt) > 8*time.Second ||
			i > 0 && capture.TakenAt.Sub(captures[i-1].TakenAt) > 4*time.Second {
			return reviewStack, "different_time"
		}
	}
	return reviewSequence, "burst"
}

func saveReviewedStack(tx *gorm.DB, session *entity.Session, items []Item, preferred string, centers map[string]string) error {
	plan := bulkPlan{reviewed: true, centers: centers, claimed: make(map[string]bool)}
	plan.add(items[0], items[1:])
	if len(plan.groups) != 1 || len(plan.groups[0].Members) != len(items)-1 {
		return errors.New("the selection joins different stacks")
	}
	if root, compatible := reviewStackRoot(items, centers); preferred != "" && compatible && root == "" {
		plan.groups[0].PreferredUID = preferred
	}
	return plan.save(tx, session, &BulkResult{})
}

func reviewStackRoot(items []Item, centers map[string]string) (string, bool) {
	root := ""
	for _, item := range items {
		current := centers[item.UID]
		if root != "" && current != "" && current != root {
			return "", false
		}
		if current != "" {
			root = current
		}
	}
	return root, true
}

func enoughPerceptualSimilarity(e Evidence) bool {
	algorithm, ok := Find(e.Algorithm)
	return ok && algorithm.Kind == "image" && e.Score >= algorithm.Minimum
}

func membersForReview(g Group, confirmations int) reviewFinding {
	result := reviewFinding{version: g.Version, perceptual: true, perceptualMembers: make(map[string]bool)}
	result.perceptualMembers[g.Center.UID] = true
	for _, m := range g.Members {
		result.edges = append(result.edges, findingPairKey(g.Center, m.Item))
		if g.Stacked || g.NativeStack || m.Copy || len(m.Evidence) < confirmations ||
			slices.ContainsFunc(m.Evidence, func(e Evidence) bool { return strings.HasSuffix(e.Algorithm, "-photo-in-video") }) {
			continue
		}
		result.perceptualMembers[m.UID] = slices.ContainsFunc(m.Evidence, enoughPerceptualSimilarity)
		result.items = append(result.items, m.Item)
	}
	if len(result.items) > 0 && !g.Center.Copy && g.Center.LibraryUID == "" {
		result.items = append([]Item{g.Center}, result.items...)
	}
	return result
}

func reviewFindingForPhotoPair(p PhotoPair, centers map[string]string) reviewFinding {
	finding := reviewFinding{version: p.Version, edges: []pair{findingPairKey(p.Left, p.Right)}, centers: centers,
		perceptual: slices.ContainsFunc(p.Votes, enoughPerceptualSimilarity)}
	if !p.Stacked {
		finding.items = []Item{p.Left, p.Right}
	}
	return finding
}

func ReviewFinding(ctx context.Context, conf *config.Config, session *entity.Session, request ReviewRequest, allowAlbum bool) (result ReviewResult, album *entity.Album, err error) {
	var selected []Item
	defer func() {
		if err == nil && request.Action == "" && request.Parts == nil {
			// A list preview must not start thousands of OCR jobs on scroll.
			// Opening the comparison still runs the full text check.
			result.checkText(ctx, selected, !request.Listing || len(selected) <= 10)
		}
	}()
	run := func(tx *gorm.DB, finding reviewFinding) error {
		result, album, err = applyFinding(tx, session, request, finding, allowAlbum, request.Action == "")
		if request.Action == "" {
			included := make(map[string]bool, len(result.Selected))
			for _, id := range result.Selected {
				included[id] = true
			}
			for _, item := range finding.items {
				if included[item.UID] {
					selected = append(selected, item)
				}
			}
		}
		return err
	}
	if request.Pair != nil && request.Filter == nil {
		err = withPhotoPair(ctx, conf, session, *request.Pair, func(tx *gorm.DB, p PhotoPair, centers map[string]string) error {
			return run(tx, reviewFindingForPhotoPair(p, centers))
		})
		return
	}
	if request.Filter == nil || request.Pair != nil || request.Version == "" ||
		request.Confirmations < 1 || request.Confirmations > len(request.Filter.Minimum) {
		return result, nil, errors.New("invalid finding")
	}
	err = conf.Db().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		finding, err := resolveReviewGroup(tx, session, request, cachedReviewGroup)
		if err != nil {
			return err
		}
		return run(tx, finding)
	})
	return
}

func applyFinding(tx *gorm.DB, session *entity.Session, request ReviewRequest, finding reviewFinding, allowAlbum, deferText bool) (result ReviewResult, album *entity.Album, err error) {
	if request.Parts != nil {
		result, err = reviewPartition(tx, session, request, finding)
		return result, nil, err
	}
	result.PartitionEligible = make([]string, 0, len(finding.items))
	for _, item := range finding.items {
		if item.Kind == "photo" {
			result.PartitionEligible = append(result.PartitionEligible, item.UID)
		}
	}
	result.CanPartition = len(result.PartitionEligible) >= 3
	result.Eligible = make([]string, 0, len(finding.items))
	result.Selected = make([]string, 0, len(finding.items))
	wanted := make(map[string]bool, len(request.Selected))
	for _, id := range request.Selected {
		wanted[id] = true
	}
	var items []Item
	var ids []string
	for _, item := range finding.items {
		result.Eligible = append(result.Eligible, item.UID)
		if request.Selected == nil || wanted[item.UID] {
			items = append(items, item)
			ids = append(ids, item.FileUID)
			result.Selected = append(result.Selected, item.UID)
		}
	}
	if request.Selected != nil && len(wanted) != len(items) {
		return result, nil, errors.New("the selection has changed")
	}

	captures, err := loadReviewCaptures(tx, session, ids, request.Action != "")
	if err != nil {
		return result, nil, err
	}
	if finding.cachedSuggestion && !suggestionFilesMatch(items, captures) {
		return ReviewResult{}, nil, errors.New("the finding has changed")
	}
	result.CanDistinct = canMarkDistinct(items, finding.centers)
	root, compatible := reviewStackRoot(items, finding.centers)
	result.StackCenter = root
	for _, c := range captures {
		result.Captures = append(result.Captures, captureDetail{c.FileUID, c.FileCodec, c.FileColorProfile, c.TakenAt, c.PhotoFocalLength, c.PhotoIso, c.PhotoFNumber})
	}
	if len(items) > 0 {
		g := Group{Center: items[0]}
		for _, item := range items[1:] {
			g.Members = append(g.Members, Member{Item: item})
		}
		result.PreferredUID = preferredPhoto(g)
		if root != "" {
			result.PreferredUID = root
		}
	}
	result.CanStack = len(items) >= 2 && compatible
	perceptual := finding.perceptual && !slices.ContainsFunc(items, func(item Item) bool {
		return finding.perceptualMembers != nil && !finding.perceptualMembers[item.UID]
	})
	result.CanSequence = len(items) >= 2 && allowAlbum &&
		!slices.ContainsFunc(items, func(item Item) bool { return item.Kind != "photo" })
	switch {
	case result.CanStack || result.CanSequence:
		result.Default, result.Reason = inferReview(captures, perceptual)
		if result.Default == reviewSequence && !result.CanSequence {
			result.Default, result.Reason = reviewStack, "sequence_unavailable"
		} else if result.Default == reviewStack && !result.CanStack {
			result.Default, result.Reason = reviewIgnore, "stack_conflict"
		}
	default:
		result.Default, result.Reason = reviewIgnore, "selection_unavailable"
	}
	raw, _ := json.Marshal([]any{finding.version, result.Selected, captures, result.Default, result.Reason, result.CanStack, result.CanSequence, result.CanDistinct, result.StackCenter, result.PreferredUID})
	result.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	if !deferText {
		result.checkText(tx.Statement.Context, items, false)
	}
	if request.Action == "" {
		return result, nil, nil
	}
	if request.Revision != result.Revision {
		return result, nil, errors.New("the preview has changed")
	}
	action := request.Action
	if action == "default" {
		if result.Default == "review" {
			return result, nil, errTextReview
		}
		action = result.Default
	}
	switch action {
	case reviewStack:
		if !result.CanStack {
			return result, nil, errors.New("stack unavailable")
		}
		if request.Preferred != "" && (!slices.Contains(result.Selected, request.Preferred) || result.StackCenter != "" && request.Preferred != result.StackCenter) {
			return result, nil, errors.New("the selected default is unavailable")
		}
		err = saveReviewedStack(tx, session, items, request.Preferred, finding.centers)
	case reviewDistinct:
		if !result.CanDistinct {
			return result, nil, errors.New("select separate photos with different content")
		}
		edges := distinctEdges(items)
		err = markDistinctPhotos(tx, session, edges)
		if err == nil {
			result.DistinctCount = len(edges)
		}
	case reviewIgnore:
		err = saveReviewDecisions(tx, session, finding.edges, "")
	case reviewSequence:
		if !result.CanSequence {
			return result, nil, errors.New("sequence unavailable")
		}
		if err := checkDistinctCombination(tx, reviewPhotoUIDs(items), ""); err != nil {
			return result, nil, err
		}
		album, err = createReviewSequence(tx, session, captures, items)
		if err == nil {
			result.AlbumUID = album.AlbumUID
		}
	default:
		err = errors.New("invalid review action")
	}
	return
}

func loadReviewCaptures(tx *gorm.DB, session *entity.Session, ids []string, lock bool) ([]reviewCapture, error) {
	var captures []reviewCapture
	if len(ids) > 0 {
		query := sourceQuery(tx).Where("files.file_uid IN ?", ids)
		if session != nil {
			query = search.ScopeVisiblePhotos(query, session)
		}
		query = query.Select("files.file_uid, files.photo_uid, files.file_hash, files.file_name, files.media_type, files.file_size, files.file_width, files.file_height, files.file_orientation, files.file_codec, files.file_color_profile, photos.taken_at, photos.taken_at_local, photos.taken_src, photos.camera_id, photos.camera_serial, photos.lens_id, photos.photo_f_number, photos.photo_focal_length, photos.photo_iso").
			Order("photos.taken_at, files.file_uid")
		if lock {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Scan(&captures).Error; err != nil {
			return nil, err
		}
		if len(captures) != len(ids) {
			return nil, errors.New("one or more files are no longer available")
		}
	}
	return captures, nil
}

func createReviewSequence(tx *gorm.DB, session *entity.Session, captures []reviewCapture, items []Item) (*entity.Album, error) {
	labelTime := captures[0].TakenAtLocal
	if labelTime.IsZero() {
		labelTime = captures[0].TakenAt
	}
	title := "Sequência · " + labelTime.Format("2006-01-02 15:04:05")
	album := entity.NewUserAlbum(title, entity.AlbumManual, entity.DefaultOrderAlbum, reviewOwner(session))
	album.AlbumPrivate = true
	if err := tx.Create(album).Error; err != nil {
		return nil, err
	}
	for i, capture := range captures {
		relation := entity.NewPhotoAlbum(capture.PhotoUID, album.AlbumUID)
		relation.Order = i
		if err := tx.Create(relation).Error; err != nil {
			return nil, err
		}
	}
	var edges []pair
	for i, left := range items {
		for _, right := range items[i+1:] {
			edges = append(edges, findingPairKey(left, right))
		}
	}
	return album, saveReviewDecisions(tx, session, edges, album.AlbumUID)
}

func saveReviewDecisions(tx *gorm.DB, session *entity.Session, edges []pair, albumUID string) error {
	owner := reviewOwner(session)
	if len(edges) == 0 {
		return errors.New("no relationships to review")
	}
	entries := make([]entity.SimilarityReviewDecision, 0, len(edges))
	seen := make(map[pair]bool, len(edges))
	for _, edge := range edges {
		if seen[edge] {
			continue
		}
		seen[edge] = true
		entries = append(entries, entity.SimilarityReviewDecision{
			Owner: owner, LeftUID: edge.left, RightUID: edge.right, AlbumUID: albumUID,
		})
	}
	if albumUID == "" {
		return tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(entries, 128).Error
	}
	// A competing decision must not create a second sequence for the same selection.
	return tx.CreateInBatches(entries, 128).Error
}
