package restapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/auth/actor"
	"platrium/internal/auth/session"
	"platrium/internal/auth/token"
	"platrium/internal/authz"
)

// How long a file token works.
const (
	defaultFileTokenLifetime = time.Hour
	minFileTokenLifetime     = time.Minute
)

// fileTokenRoutes are the only ones that take a file token. Every handler here looks at
// fileGrantFrom, and compares the file it is asked for with the token's. Everywhere else
// session.Bearer refuses the token, because it doesn't know it.
var fileTokenRoutes = map[string]bool{
	"GET /files/token":                    true,
	"GET /files/lock":                     true,
	"POST /files/lock":                    true,
	"DELETE /files/lock":                  true,
	"POST /files/downloadsession/init":    true,
	"POST /files/downloadsession/chunks":  true,
	"POST /files/downloadsession/refresh": true,
	"POST /files/uploadsession/init":      true,
	"POST /files/uploadsession/chunks":    true,
	"POST /files/uploadsession/commit":    true,
}

// fileGrant is what the file token of a request allows.
type fileGrant struct {
	*token.FileGrant
	principal authz.Principal
}

// covers says whether something belongs to the token's file.
func (g *fileGrant) covers(tenantID, fileID string) bool {
	return tenantID == g.TenantID && fileID == g.FileID
}

var (
	errOtherFile = fmt.Errorf("%w: the token is for another file", apperr.ErrForbidden)
	errReadOnly  = fmt.Errorf("%w: the token is only for reading", apperr.ErrForbidden)
)

type fileGrantKey struct{}

func fileGrantFrom(ctx context.Context) (*fileGrant, bool) {
	g, ok := ctx.Value(fileGrantKey{}).(*fileGrant)
	return g, ok
}

// AcceptFileTokens lets requests with a file token through to the routes that take one. Such a
// request has no session, so a handler that doesn't expect a file token treats it as one from a
// visitor. Place it before the session middleware. prefix is where the routes are mounted.
func (a *RestAPI) AcceptFileTokens(prefix string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secret, _ := session.BearerFromHeader(r.Header.Get("Authorization"))
			path, mounted := strings.CutPrefix(r.URL.Path, prefix)
			if !token.LooksLikeFileToken(secret) || !mounted || !fileTokenRoutes[r.Method+" "+path] {
				next.ServeHTTP(w, r)
				return
			}
			grant, err := a.resolveFileToken(r.Context(), secret)
			if err != nil {
				session.RejectBearer(w, err)
				return
			}
			r = r.Clone(context.WithValue(grant.As(r.Context()), fileGrantKey{}, grant))
			r.Header.Del("Authorization")
			r.Header.Del("Cookie")
			next.ServeHTTP(w, r)
		})
	}
}

func (a *RestAPI) resolveFileToken(ctx context.Context, secret string) (*fileGrant, error) {
	g, err := a.FileTokens.Validate(ctx, secret)
	if err != nil {
		return nil, err
	}
	user, err := a.Actors.ForCredential(ctx, g.TenantID, g.UserID, g.IssuedAt)
	if errors.Is(err, actor.ErrUnauthenticated) {
		g.Refused(ctx, "its user is disabled or was signed out")
		return nil, token.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return &fileGrant{FileGrant: g, principal: user.Principal}, nil
}

// FileTokenCreate implements POST /files/token.
func (a *RestAPI) FileTokenCreate(ctx context.Context, request FileTokenCreateRequestObject) (FileTokenCreateResponseObject, error) {
	caller, ok := a.authFrom(ctx)
	if !ok {
		return FileTokenCreate401JSONResponse{Message: ptr("sign in to create a file token")}, nil
	}
	req := request.Body
	if req == nil || req.FileId == "" {
		return FileTokenCreate400JSONResponse{Message: ptr("file_id is required")}, nil
	}
	lifetime := defaultFileTokenLifetime
	if req.Lifetime != nil {
		lifetime = time.Duration(*req.Lifetime) * time.Second
	}
	if lifetime < minFileTokenLifetime || lifetime > token.MaxFileLifetime {
		return FileTokenCreate400JSONResponse{Message: ptr("lifetime must be between a minute and 12 hours")}, nil
	}

	principal, err := a.Actors.Principal(ctx)
	if err != nil {
		return nil, err
	}
	file, err := a.FSOps.GetFileForDownload(ctx, principal, req.FileId, "")
	switch {
	case errors.Is(err, apperr.ErrNotFound):
		return FileTokenCreate404JSONResponse{Message: ptr("there is no such file")}, nil
	case errors.Is(err, apperr.ErrForbidden):
		return FileTokenCreate403JSONResponse{Message: ptr("you may not download this file")}, nil
	case err != nil:
		return nil, err
	}
	mayWrite := deref(req.MayWrite)
	if mayWrite && !file.Caps.Has(authz.CapEdit) {
		return FileTokenCreate403JSONResponse{Message: ptr("you may not edit this file")}, nil
	}

	grant := token.FileGrant{
		TenantID: principal.TenantID, UserID: principal.UserID, FileID: file.ID,
		MayWrite: mayWrite, EndsAt: time.Now().UTC().Add(lifetime).Truncate(time.Second),
	}
	secret, err := a.FileTokens.Issue(ctx, grant, caller.info.TokenID)
	if err != nil {
		return nil, err
	}
	return FileTokenCreate200JSONResponse{Token: secret, EndsAt: grant.EndsAt}, nil
}

// FileTokenDescribe implements GET /files/token.
func (a *RestAPI) FileTokenDescribe(ctx context.Context, _ FileTokenDescribeRequestObject) (FileTokenDescribeResponseObject, error) {
	g, ok := fileGrantFrom(ctx)
	if !ok {
		return FileTokenDescribe401JSONResponse{Message: ptr("send a file token")}, nil
	}
	file, err := a.FSOps.GetFileForDownload(ctx, g.principal, g.FileID, "")
	if errors.Is(err, apperr.ErrNotFound) || errors.Is(err, apperr.ErrForbidden) {
		return FileTokenDescribe404JSONResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	owner, err := a.FSOps.OwnerOf(ctx, g.TenantID, file.ID)
	if err != nil {
		return nil, err
	}
	user, err := a.UserStore.Get(ctx, g.TenantID, g.UserID)
	if err != nil {
		return nil, err
	}
	return FileTokenDescribe200JSONResponse{
		FileId: file.ID, Name: file.Name, Size: file.Size, MimeType: file.MimeType, VersionId: file.VersionID,
		MayWrite: g.MayWrite && file.Caps.Has(authz.CapEdit),
		OwnerId:  owner,
		UserId:   user.ID, UserName: user.DisplayName, EndsAt: g.EndsAt,
	}, nil
}
