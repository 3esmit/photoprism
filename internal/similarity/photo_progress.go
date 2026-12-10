package similarity

import (
	"context"
	"errors"
	"sync"
)

type PhotoProgress struct{ Processed, Total int }
type photoProgressKey struct{ session, id string }
type photoProgressContext struct{}

var photoRequests sync.Map

type photoRequest struct {
	sync.Mutex
	progress PhotoProgress
}

func BeginPhotoRequest(ctx context.Context, session, id string) (context.Context, func(), error) {
	if id == "" {
		return ctx, func() {}, nil
	}
	key := photoProgressKey{session, id}
	req := &photoRequest{}
	if _, busy := photoRequests.LoadOrStore(key, req); busy {
		return ctx, nil, errors.New("request already in progress")
	}
	return context.WithValue(ctx, photoProgressContext{}, req), func() { photoRequests.Delete(key) }, nil
}

func photoPairProgress(ctx context.Context, processed, total int) {
	if req, _ := ctx.Value(photoProgressContext{}).(*photoRequest); req != nil {
		req.Lock()
		req.progress = PhotoProgress{processed, total}
		req.Unlock()
	}
}

func PhotoRequestProgress(session, id string) (PhotoProgress, bool) {
	value, ok := photoRequests.Load(photoProgressKey{session, id})
	if !ok {
		return PhotoProgress{}, false
	}
	req := value.(*photoRequest)
	req.Lock()
	defer req.Unlock()
	return req.progress, true
}
