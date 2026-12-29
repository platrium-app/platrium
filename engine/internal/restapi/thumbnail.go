package restapi

import (
	"bytes"
	"context"
	"errors"

	"platrium/internal/apperr"
	"platrium/internal/auth/actor"
	"platrium/internal/infra/storage"
)

// FileThumbnailRead implements GET /files/thumbnail.
func (a *RestAPI) FileThumbnailRead(ctx context.Context, request FileThumbnailReadRequestObject) (FileThumbnailReadResponseObject, error) {
	versionID := deref(request.Params.VersionId)
	p, err := a.Actors.Principal(ctx)
	var picture []byte
	if err == nil {
		id, lookErr := a.FSOps.GetThumbnail(ctx, p, request.Params.FileId, versionID)
		if err = lookErr; err == nil {
			picture, err = a.StorageManager.ReadChunk(ctx, id)
		}
	}
	switch {
	case errors.Is(err, actor.ErrUnauthenticated):
		return FileThumbnailRead401JSONResponse{Message: ptr("sign in to see the thumbnail")}, nil
	case errors.Is(err, apperr.ErrNotFound), errors.Is(err, storage.ErrUnreadable):
		return FileThumbnailRead404JSONResponse{Message: ptr("there is no such thumbnail")}, nil
	case errors.Is(err, apperr.ErrForbidden):
		return FileThumbnailRead403JSONResponse{Message: ptr("you may not download this file")}, nil
	case err != nil:
		return nil, err
	}
	keep := "private, no-cache"
	if versionID != "" {
		keep = "private, max-age=604800, immutable"
	}
	return FileThumbnailRead200ImagejpegResponse{
		Body: bytes.NewReader(picture), ContentLength: int64(len(picture)),
		Headers: FileThumbnailRead200ResponseHeaders{CacheControl: keep},
	}, nil
}
