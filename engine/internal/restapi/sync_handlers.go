package restapi

import (
	"context"
	"errors"
	"log"

	"platrium/internal/apperr"
	"platrium/internal/auth/actor"
	"platrium/internal/auth/session"
	"platrium/internal/fsops"
)

// defaultFeedPage is how many changes a page has unless the client asks for more or
// fewer.
const defaultFeedPage = 500

func syncItem(r *fsops.DriveItemRecord) SyncItem {
	kind := File
	if r.IsFolder() {
		kind = Folder
	}
	return SyncItem{
		Id: r.ID, ParentId: r.ParentID, Name: r.Name, Kind: kind,
		Size: r.Size, MimeType: r.MimeType, VersionId: r.VersionID,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Capabilities: r.Caps.Verbs(),
	}
}

// SyncRoots handles GET /sync/roots: what the user can keep a copy of.
func (api *RestAPI) SyncRoots(ctx context.Context, _ SyncRootsRequestObject) (SyncRootsResponseObject, error) {
	p, err := api.Actors.Principal(ctx)
	if errors.Is(err, actor.ErrUnauthenticated) {
		return SyncRoots401JSONResponse{Message: ptr("sign in first")}, nil
	}
	if err != nil {
		return nil, err
	}
	roots, err := api.FSOps.FeedRoots(ctx, p)
	if err != nil {
		return nil, err
	}
	out := SyncRoots200JSONResponse{Roots: make([]SyncRoot, len(roots))}
	for i, r := range roots {
		item := syncItem(r.Item)
		item.ParentId = nil
		out.Roots[i] = SyncRoot{Item: item, DriveId: r.Item.DriveID, Token: r.Token}
	}
	drives := make(map[string]int64, len(roots))
	for _, r := range roots {
		drives[r.Item.DriveID] = r.Generation
	}
	api.remember(ctx, func(deviceID string) error { return api.Devices.Follows(ctx, deviceID, drives) })
	return out, nil
}

// SyncChanges handles GET /sync/roots/{root_id}/changes: what changed since a token.
func (api *RestAPI) SyncChanges(ctx context.Context, request SyncChangesRequestObject) (SyncChangesResponseObject, error) {
	p, err := api.Actors.Principal(ctx)
	if errors.Is(err, actor.ErrUnauthenticated) {
		return SyncChanges401JSONResponse{Message: ptr("sign in first")}, nil
	}
	if err != nil {
		return nil, err
	}
	limit := defaultFeedPage
	if l := request.Params.Limit; l != nil {
		if limit = int(*l); limit < 1 || limit > fsops.MaxFeedPage {
			return SyncChanges400JSONResponse{Message: ptr("limit must be between 1 and 1000")}, nil
		}
	}
	page, err := api.FSOps.FeedChanges(ctx, p, request.RootId, request.Params.Since, limit)
	switch {
	case errors.Is(err, fsops.ErrTokenExpired):
		return SyncChanges410JSONResponse{Message: ptr(err.Error())}, nil
	case errors.Is(err, apperr.ErrInvalid):
		return SyncChanges400JSONResponse{Message: ptr(err.Error())}, nil
	case errors.Is(err, apperr.ErrForbidden):
		return SyncChanges403JSONResponse{Message: ptr(err.Error())}, nil
	case errors.Is(err, apperr.ErrNotFound):
		return SyncChanges404JSONResponse{Message: ptr(err.Error())}, nil
	case err != nil:
		return nil, err
	}
	if !page.More {
		api.remember(ctx, func(deviceID string) error {
			return api.Devices.Read(ctx, deviceID, page.DriveID, page.Generation)
		})
	}
	out := SyncChanges200JSONResponse{Changes: make([]SyncChange, len(page.Entries)), Next: page.Next, More: page.More}
	for i, e := range page.Entries {
		out.Changes[i] = SyncChange{Id: e.ItemID, Relist: e.Relist}
		if e.Item != nil {
			out.Changes[i].Item = ptr(syncItem(e.Item))
		}
	}
	return out, nil
}

// remember saves what a device knows, so that it gets a push once there is more. If that
// fails, the device finds out later than it could.
func (api *RestAPI) remember(ctx context.Context, save func(deviceID string) error) {
	caller, ok := api.authFrom(ctx)
	if api.Push == nil || !ok || caller.info.Kind != session.AuthKindDevice {
		return
	}
	if err := save(caller.info.DeviceID); err != nil {
		log.Printf("restapi: %v", err)
	}
}
