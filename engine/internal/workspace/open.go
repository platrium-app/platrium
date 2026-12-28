package workspace

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/auth/token"
	"platrium/internal/authz"
)

// fileTypesAge is after how long an app is asked again what it opens. Microsoft suggests 12
// to 24 hours.
const fileTypesAge = 24 * time.Hour

// Choice is the app that opens a file for a user.
type Choice struct {
	App *App
	// Edit says that the user can edit the file in it, and not only view it.
	Edit bool
	link string
}

// choose looks for how an app opens a file. Whoever may edit gets the editor if there is
// one. For others an app that only has an editor is fine too: Conduit tells it that the file
// is read-only, and the token can't write.
func (a *App) choose(fileName string, mayEdit bool) *Choice {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(fileName), "."))
	var view, edit *FileType
	for i, t := range a.FileTypes {
		switch {
		case ext == "" || t.Extension != ext:
		case t.Edit:
			edit = &a.FileTypes[i]
		default:
			view = &a.FileTypes[i]
		}
	}
	switch {
	case edit != nil && (mayEdit || view == nil):
		return &Choice{App: a, Edit: mayEdit, link: edit.Link}
	case view != nil:
		return &Choice{App: a, link: view.Link}
	}
	return nil
}

// Choose returns the app that opens a file of a tenant, or nil if none does: the oldest one
// that can edit it if the user may, else the oldest one that opens it. caps is what the user may
// do with the file.
func (w *Workspace) Choose(ctx context.Context, tenantID, fileName string, caps authz.Capability) (*Choice, error) {
	if !w.Ready() || !caps.Has(authz.CapDownload) {
		return nil, nil
	}
	apps, err := w.Apps(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	mayEdit := caps.Has(authz.CapEdit)
	var first *Choice
	for _, a := range apps {
		if !a.Enabled {
			continue
		}
		c := a.choose(fileName, mayEdit)
		if c != nil && c.Edit {
			return c, nil
		}
		if first == nil {
			first = c
		}
	}
	return first, nil
}

// Opened is a file in an app. The browser sends the token to the link.
type Opened struct {
	*Choice
	Link   string
	Token  string
	EndsAt time.Time
}

// Open opens a file in an app: for editing if the user may, else for viewing. madeWith is the
// ID of the token that the user came with, or empty for a browser.
func (w *Workspace) Open(ctx context.Context, p authz.Principal, fileID, madeWith string) (*Opened, error) {
	file, err := w.files.GetFileForDownload(ctx, p, fileID, "")
	if err != nil {
		return nil, err
	}
	choice, err := w.Choose(ctx, p.TenantID, file.Name, file.Caps)
	if err != nil {
		return nil, err
	}
	if choice != nil && w.now().Sub(choice.App.FileTypesReadAt) > fileTypesAge {
		// If the app doesn't answer, what it said last time has to do.
		if app, err := w.refresh(ctx, p.TenantID, choice.App); err == nil {
			choice = app.choose(file.Name, file.Caps.Has(authz.CapEdit))
		}
	}
	if choice == nil {
		return nil, fmt.Errorf("%w: no app opens this file", apperr.ErrNotFound)
	}
	grant := token.FileGrant{
		TenantID: p.TenantID, UserID: p.UserID, FileID: file.ID,
		App: choice.App.Name, MayWrite: choice.Edit, EndsAt: w.now().Add(token.MaxFileLifetime).Truncate(time.Second),
	}
	secret, err := w.tokens.Issue(ctx, grant, madeWith)
	if err != nil {
		return nil, err
	}
	return &Opened{Choice: choice, Link: w.linkFor(choice.link, file.ID), Token: secret, EndsAt: grant.EndsAt}, nil
}
