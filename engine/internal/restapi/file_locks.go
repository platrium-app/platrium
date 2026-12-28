package restapi

import (
	"context"
	"errors"

	"platrium/internal/apperr"
	"platrium/internal/auth/actor"
	"platrium/internal/authz"
	"platrium/internal/fsops"
)

// lockCaller returns who asks for a file's lock, from the user's own sign-in or a file token.
func (a *RestAPI) lockCaller(ctx context.Context, fileID string, write bool) (authz.Principal, error) {
	g, ok := fileGrantFrom(ctx)
	switch {
	case !ok:
		return a.Actors.Principal(ctx)
	case fileID != g.FileID:
		a.FSOps.Refused(ctx, fileID, errOtherFile)
		return authz.Principal{}, apperr.ErrNotFound
	case write && !g.MayWrite:
		a.FSOps.Refused(ctx, fileID, errReadOnly)
		return authz.Principal{}, apperr.ErrForbidden
	}
	return g.principal, nil
}

func lockBody(l *fsops.FileLock) *FilesFileLock {
	if l == nil {
		return nil
	}
	out := &FilesFileLock{LockId: l.LockID, UserId: l.UserID, UserName: l.UserName, BaseVersionId: l.BaseVersionID, EndsAt: l.EndsAt}
	if l.Holder != "" {
		out.Holder = &l.Holder
	}
	return out
}

// FileLocksRead implements GET /files/lock.
func (a *RestAPI) FileLocksRead(ctx context.Context, request FileLocksReadRequestObject) (FileLocksReadResponseObject, error) {
	p, err := a.lockCaller(ctx, request.Params.FileId, false)
	var lock *fsops.FileLock
	if err == nil {
		lock, err = a.FSOps.GetLock(ctx, p, request.Params.FileId)
	}
	switch {
	case errors.Is(err, actor.ErrUnauthenticated):
		return FileLocksRead401JSONResponse{Message: ptr("sign in to see who works on a file")}, nil
	case errors.Is(err, apperr.ErrNotFound), errors.Is(err, apperr.ErrForbidden):
		return FileLocksRead404JSONResponse{Message: ptr("there is no such file")}, nil
	case err != nil:
		return nil, err
	}
	return FileLocksRead200JSONResponse{Lock: lockBody(lock)}, nil
}

// FileLocksTake implements POST /files/lock.
func (a *RestAPI) FileLocksTake(ctx context.Context, request FileLocksTakeRequestObject) (FileLocksTakeResponseObject, error) {
	req := request.Body
	if req == nil {
		return FileLocksTake400JSONResponse{Message: ptr("missing request body")}, nil
	}
	p, err := a.lockCaller(ctx, req.FileId, true)
	var lock *fsops.FileLock
	if err == nil {
		lock, err = a.FSOps.TakeLock(ctx, p, fsops.LockRequest{
			FileID: req.FileId, LockID: req.LockId, Replaces: deref(req.Replaces), Holder: deref(req.Holder),
		})
	}
	var locked *fsops.LockedError
	switch {
	case errors.As(err, &locked):
		return FileLocksTake409JSONResponse{Message: ptr(err.Error()), Lock: lockBody(locked.Lock)}, nil
	case errors.Is(err, apperr.ErrInvalid):
		return FileLocksTake400JSONResponse{Message: ptr(err.Error())}, nil
	case errors.Is(err, actor.ErrUnauthenticated):
		return FileLocksTake401JSONResponse{Message: ptr("sign in to lock a file")}, nil
	case errors.Is(err, apperr.ErrNotFound):
		return FileLocksTake404JSONResponse{Message: ptr("there is no such file")}, nil
	case errors.Is(err, apperr.ErrForbidden):
		return FileLocksTake403JSONResponse{Message: ptr("you may not edit this file")}, nil
	case err != nil:
		return nil, err
	}
	return FileLocksTake200JSONResponse{Lock: lockBody(lock)}, nil
}

// FileLocksRelease implements DELETE /files/lock.
func (a *RestAPI) FileLocksRelease(ctx context.Context, request FileLocksReleaseRequestObject) (FileLocksReleaseResponseObject, error) {
	p, err := a.lockCaller(ctx, request.Params.FileId, true)
	if err == nil {
		err = a.FSOps.ReleaseLock(ctx, p, request.Params.FileId, request.Params.LockId)
	}
	var locked *fsops.LockedError
	switch {
	case errors.As(err, &locked):
		return FileLocksRelease409JSONResponse{Message: ptr(err.Error()), Lock: lockBody(locked.Lock)}, nil
	case errors.Is(err, actor.ErrUnauthenticated):
		return FileLocksRelease401JSONResponse{Message: ptr("sign in to release a lock")}, nil
	case errors.Is(err, apperr.ErrNotFound):
		return FileLocksRelease404JSONResponse{Message: ptr("there is no such file")}, nil
	case errors.Is(err, apperr.ErrForbidden):
		return FileLocksRelease403JSONResponse{Message: ptr("you may not edit this file")}, nil
	case err != nil:
		return nil, err
	}
	return FileLocksRelease204Response{}, nil
}
