package workspace

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"platrium/internal/apperr"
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
	row, err := w.db.WorkspaceApp.Query().Where(workspaceapp.ID(id), workspaceapp.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, errNoApp
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load the workspace app: %w", err)
	}
	return appFromEnt(row), nil
}

var errNoApp = fmt.Errorf("%w: app not found", apperr.ErrNotFound)

// change updates one app of a tenant and returns it.
func (w *Workspace) change(ctx context.Context, tenantID, id string, set func(*ent.WorkspaceAppUpdate)) (*App, error) {
	update := w.db.WorkspaceApp.Update().Where(workspaceapp.ID(id), workspaceapp.TenantID(tenantID))
	set(update)
	if err := update.Exec(ctx); err != nil {
		return nil, fmt.Errorf("failed to save the workspace app: %w", err)
	}
	return w.app(ctx, tenantID, id)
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
	row, err := w.db.WorkspaceApp.Create().SetTenantID(tenantID).SetProtocol(string(in.Protocol)).
		SetName(in.Name).SetURL(in.URL).SetFileTypes(types).SetFileTypesReadAt(w.now()).Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to save the workspace app: %w", err)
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
	return w.change(ctx, tenantID, id, func(u *ent.WorkspaceAppUpdate) {
		u.SetName(in.Name).SetProtocol(string(in.Protocol)).SetURL(in.URL).SetFileTypes(types).SetFileTypesReadAt(w.now())
	})
}

// SetAppEnabled turns an app on or off. The caller checks that the user may.
func (w *Workspace) SetAppEnabled(ctx context.Context, tenantID, id string, enabled bool) (*App, error) {
	return w.change(ctx, tenantID, id, func(u *ent.WorkspaceAppUpdate) { u.SetEnabled(enabled) })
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
	return w.change(ctx, tenantID, app.ID, func(u *ent.WorkspaceAppUpdate) {
		// Somebody may have changed the address meanwhile.
		u.Where(workspaceapp.URL(app.URL)).SetFileTypes(types).SetFileTypesReadAt(w.now())
	})
}

// DeleteApp deletes an app. The caller checks that the user may.
func (w *Workspace) DeleteApp(ctx context.Context, tenantID, id string) error {
	n, err := w.db.WorkspaceApp.Delete().Where(workspaceapp.ID(id), workspaceapp.TenantID(tenantID)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete the workspace app: %w", err)
	}
	if n == 0 {
		return errNoApp
	}
	return nil
}
