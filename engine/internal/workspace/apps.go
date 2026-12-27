package workspace

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/workspaceapp"
	"platrium/internal/infra/db/schema"
)

const (
	// maxApps is how many apps a tenant can have. All of them are read to find the one for a file.
	maxApps    = 20
	maxNameLen = 60
	maxURLLen  = 2048
)

// Protocol is how Platrium and an app talk to each other.
type Protocol string

// WOPI is the only one so far.
const WOPI Protocol = "WOPI"

// FileType is one kind of file that an app opens.
type FileType = schema.WorkspaceFileType

// App is a WorkSpace app of a tenant.
type App struct {
	ID, Name, URL   string
	Protocol        Protocol
	Enabled         bool
	FileTypes       []FileType
	FileTypesReadAt time.Time
}

func appFromEnt(a *ent.WorkspaceApp) *App {
	return &App{
		ID: a.ID, Name: a.Name, URL: a.URL, Protocol: Protocol(a.Protocol), Enabled: a.Enabled,
		FileTypes: a.FileTypes, FileTypesReadAt: a.FileTypesReadAt.UTC(),
	}
}

// AppInput is what an administrator says about an app.
type AppInput struct {
	Name, URL string
	Protocol  Protocol
}

func (in *AppInput) clean() error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return fmt.Errorf("%w: an app needs a name", apperr.ErrInvalid)
	}
	if utf8.RuneCountInString(in.Name) > maxNameLen {
		return fmt.Errorf("%w: an app's name can have %d characters", apperr.ErrInvalid, maxNameLen)
	}
	if in.Protocol != WOPI {
		return fmt.Errorf("%w: this type of app isn't supported", apperr.ErrInvalid)
	}
	u, err := parseAddress(in.URL)
	if err != nil {
		return err
	}
	in.URL = u.String()
	return nil
}

// parseAddress reads the address of a server, which may be in a folder of its host. The
// result doesn't end in a slash.
func parseAddress(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || len(raw) > maxURLLen || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: enter an address such as https://document-editor.platrium.org", apperr.ErrInvalid)
	}
	return url.Parse(strings.TrimRight(u.String(), "/"))
}

// Apps returns a tenant's apps, the oldest first.
func (w *Workspace) Apps(ctx context.Context, tenantID string) ([]*App, error) {
	rows, err := w.db.WorkspaceApp.Query().Where(workspaceapp.TenantID(tenantID)).
		Order(workspaceapp.ByCreatedAt(), workspaceapp.ByID()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list workspace apps: %w", err)
	}
	out := make([]*App, len(rows))
	for i, a := range rows {
		out[i] = appFromEnt(a)
	}
	return out, nil
}

func (w *Workspace) app(ctx context.Context, tenantID, id string) (*App, error) {
	row, err := loadApp(ctx, w.db.Client, tenantID, id)
	if err != nil {
		return nil, err
	}
	return appFromEnt(row), nil
}

func loadApp(ctx context.Context, c *ent.Client, tenantID, id string) (*ent.WorkspaceApp, error) {
	row, err := c.WorkspaceApp.Query().Where(workspaceapp.ID(id), workspaceapp.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, errNoApp
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load the workspace app: %w", err)
	}
	return row, nil
}

var errNoApp = fmt.Errorf("%w: app not found", apperr.ErrNotFound)

// change updates one app of a tenant and returns it. set says what the audit log gets, which
// is nothing if that has no action.
func (w *Workspace) change(ctx context.Context, tenantID, id string, set func(*ent.WorkspaceApp, *ent.WorkspaceAppUpdateOne) audit.Event) (*App, error) {
	var saved *ent.WorkspaceApp
	err := w.db.WithTx(ctx, func(tx *ent.Tx) error {
		row, err := loadApp(ctx, tx.Client(), tenantID, id)
		if err != nil {
			return err
		}
		update := tx.WorkspaceApp.UpdateOneID(id)
		e := set(row, update)
		if saved, err = update.Save(ctx); err != nil {
			return fmt.Errorf("failed to save the workspace app: %w", err)
		}
		if e.Action != "" {
			e.Item = appParty(saved)
			audit.InTx(ctx, tx, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return appFromEnt(saved), nil
}

// appParty is what the audit log says about an app.
func appParty(a *ent.WorkspaceApp) audit.Party {
	return audit.Party{Type: "workspace_app", ID: a.ID, Name: a.Name}
}

// CreateApp adds an app to a tenant, once it has said what it opens. The caller checks that
// the user may.
func (w *Workspace) CreateApp(ctx context.Context, tenantID string, in AppInput) (*App, error) {
	if err := in.clean(); err != nil {
		return nil, err
	}
	if n, err := w.db.WorkspaceApp.Query().Where(workspaceapp.TenantID(tenantID)).Count(ctx); err != nil {
		return nil, fmt.Errorf("failed to count workspace apps: %w", err)
	} else if n >= maxApps {
		return nil, fmt.Errorf("%w: an organization can have %d apps", apperr.ErrInvalid, maxApps)
	}
	types, err := w.readFileTypes(ctx, in.URL)
	if err != nil {
		return nil, err
	}
	var row *ent.WorkspaceApp
	err = w.db.WithTx(ctx, func(tx *ent.Tx) (err error) {
		row, err = tx.WorkspaceApp.Create().SetTenantID(tenantID).SetProtocol(string(in.Protocol)).
			SetName(in.Name).SetURL(in.URL).SetFileTypes(types).SetFileTypesReadAt(w.now()).Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save the workspace app: %w", err)
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.AppCreated, Item: appParty(row), Details: audit.Details{"type": row.Protocol, "url": row.URL}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return appFromEnt(row), nil
}

// UpdateApp changes an app, and asks it again what it opens. The caller checks that the user
// may.
func (w *Workspace) UpdateApp(ctx context.Context, tenantID, id string, in AppInput) (*App, error) {
	if err := in.clean(); err != nil {
		return nil, err
	}
	if _, err := w.app(ctx, tenantID, id); err != nil {
		return nil, err
	}
	types, err := w.readFileTypes(ctx, in.URL)
	if err != nil {
		return nil, err
	}
	return w.change(ctx, tenantID, id, func(now *ent.WorkspaceApp, u *ent.WorkspaceAppUpdateOne) audit.Event {
		u.SetName(in.Name).SetProtocol(string(in.Protocol)).SetURL(in.URL).SetFileTypes(types).SetFileTypesReadAt(w.now())
		e := audit.Event{Action: audit.AppChanged, Details: audit.Details{}}
		e.Details.Change("name", now.Name, in.Name)
		e.Details.Change("type", now.Protocol, in.Protocol)
		e.Details.Change("url", now.URL, in.URL)
		if len(e.Details) == 0 {
			return audit.Event{}
		}
		return e
	})
}

// SetAppEnabled turns an app on or off. The caller checks that the user may.
func (w *Workspace) SetAppEnabled(ctx context.Context, tenantID, id string, enabled bool) (*App, error) {
	return w.change(ctx, tenantID, id, func(now *ent.WorkspaceApp, u *ent.WorkspaceAppUpdateOne) audit.Event {
		u.SetEnabled(enabled)
		switch {
		case now.Enabled == enabled:
			return audit.Event{}
		case enabled:
			return audit.Event{Action: audit.AppEnabled}
		}
		return audit.Event{Action: audit.AppDisabled}
	})
}

// CheckApp asks an app again what it opens. The caller checks that the user may.
func (w *Workspace) CheckApp(ctx context.Context, tenantID, id string) (*App, error) {
	app, err := w.app(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	return w.refresh(ctx, tenantID, app)
}

func (w *Workspace) refresh(ctx context.Context, tenantID string, app *App) (*App, error) {
	types, err := w.readFileTypes(ctx, app.URL)
	if err != nil {
		return nil, err
	}
	return w.change(ctx, tenantID, app.ID, func(now *ent.WorkspaceApp, u *ent.WorkspaceAppUpdateOne) audit.Event {
		if now.URL == app.URL { // somebody may have changed it meanwhile
			u.SetFileTypes(types).SetFileTypesReadAt(w.now())
		}
		return audit.Event{}
	})
}

// DeleteApp deletes an app. The caller checks that the user may.
func (w *Workspace) DeleteApp(ctx context.Context, tenantID, id string) error {
	return w.db.WithTx(ctx, func(tx *ent.Tx) error {
		row, err := loadApp(ctx, tx.Client(), tenantID, id)
		if err != nil {
			return err
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.AppDeleted, Item: appParty(row)})
		if err := tx.WorkspaceApp.DeleteOne(row).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete the workspace app: %w", err)
		}
		return nil
	})
}
