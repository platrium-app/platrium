package fsops

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/user"
)

type DriveType string

const (
	DriveTypePrivate DriveType = "PRIVATE"
	DriveTypeShared  DriveType = "SHARED"
)

type Drive struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	TenantID  string       `json:"tenant_id"`
	OwnerID   string       `json:"owner_id,omitempty"` // the owning user; empty for shared drives
	Type      DriveType    `json:"type"`               // "PRIVATE" or "SHARED"
	CreatedAt time.Time    `json:"created_at"`
	Storage   DriveStorage `json:"-"`
	// Caps is what the calling principal may do with the drive.
	Caps authz.Capability `json:"-"`
	// Labels are those of its root folder.
	Labels Labels `json:"-"`
}

func driveFromEnt(d *ent.Drive, t *ent.Tenant, caps authz.Capability) *Drive {
	var owner string
	if d.OwnerID != nil {
		owner = *d.OwnerID
	}
	return &Drive{
		Caps:      caps,
		ID:        d.ID,
		Name:      d.Name,
		TenantID:  d.TenantID,
		OwnerID:   owner,
		Type:      DriveType(d.Type),
		Storage:   DriveStorageFromEnt(d, t),
		CreatedAt: d.CreatedAt,
	}
}

// NormalizeDriveName trims a drive name. Shared-drive names are unique per
// tenant, ignoring case.
func NormalizeDriveName(name string) string { return strings.TrimSpace(name) }

// CreateDriveParams encapsulates inputs for creating a new Drive.
type CreateDriveParams struct {
	TenantID string
	// OwnerID is the owning user. It is required for PRIVATE drives and must be
	// empty for SHARED ones, which belong to the tenant.
	OwnerID string
	Name    string
	Type    DriveType // "PRIVATE" or "SHARED"
}

// CreateDriveTx creates a drive and its root folder within a given transaction.
// The root folder shares the drive's ID, so a drive ID can be used anywhere a
// folder ID is accepted.
//
// This only writes rows. Whether a caller may create a drive, and who can open
// it afterwards, are decided by the callers (see orchestrator.DriveOrchestrator).
func (f *FSOps) CreateDriveTx(ctx context.Context, tx *ent.Tx, params CreateDriveParams) (*Drive, error) {
	name := NormalizeDriveName(params.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: drive name cannot be empty", ErrInvalid)
	}

	driveID := nanoid.Must()
	create := tx.Drive.Create().
		SetID(driveID).
		SetTenantID(params.TenantID).
		SetName(name)

	switch params.Type {
	case DriveTypePrivate:
		// Tenant isolation: the owner must exist in the drive's tenant.
		owned, err := tx.User.Query().Where(user.ID(params.OwnerID), user.TenantID(params.TenantID)).Exist(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to look up drive owner: %w", err)
		}
		if !owned {
			return nil, fmt.Errorf("%w: owner not found in tenant", ErrNotFound)
		}
		create.SetType(drive.TypePRIVATE).SetOwnerID(params.OwnerID)
	case DriveTypeShared:
		if params.OwnerID != "" {
			return nil, fmt.Errorf("%w: a shared drive belongs to the tenant, not a user", ErrInvalid)
		}
		create.SetType(drive.TypeSHARED).SetSharedNameKey(strings.ToLower(name))
	default:
		return nil, fmt.Errorf("%w: invalid or missing drive type", ErrInvalid)
	}

	d, err := create.Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) && params.Type == DriveTypeShared {
			return nil, fmt.Errorf("%w: a shared drive named %q already exists", ErrConflict, name)
		}
		return nil, fmt.Errorf("failed to create drive: %w", err)
	}

	if _, err := tx.DriveItem.Create().
		SetID(driveID).
		SetTenantID(params.TenantID).
		SetDriveID(driveID).
		SetKind("FOLDER").
		SetName(name).
		Save(db.InNewDrive(ctx, d)); err != nil {
		return nil, fmt.Errorf("failed to create drive root folder: %w", err)
	}

	t, err := tx.Tenant.Get(ctx, params.TenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the drive's tenant: %w", err)
	}
	return driveFromEnt(d, t, authz.AllCaps), nil
}

// DiscardNewDrive removes a drive that was just created and never used: its
// root folder and the drive row. It refuses if anything was added to the drive
// since, so it can never destroy content. It exists to undo a half-finished
// creation.
func (f *FSOps) DiscardNewDrive(ctx context.Context, tenantID, driveID string) error {
	return f.db.LockDrive(ctx, driveID, func(ctx context.Context, tx *ent.Tx) error {
		n, err := tx.DriveItem.Query().Where(driveitem.DriveID(driveID), driveitem.TenantID(tenantID)).Count(ctx)
		if err != nil {
			return err
		}
		if n > 1 { // the root itself is the only item a fresh drive has
			return fmt.Errorf("%w: drive is not empty", ErrInvalid)
		}
		if _, err := tx.DriveItem.Delete().Where(driveitem.ID(driveID), driveitem.TenantID(tenantID)).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.Drive.Delete().Where(drive.ID(driveID), drive.TenantID(tenantID)).Exec(ctx)
		return err
	})
}

// CreateDrive creates a drive and its root folder in its own transaction.
func (f *FSOps) CreateDrive(ctx context.Context, params CreateDriveParams) (*Drive, error) {
	var created *Drive
	err := f.db.WithTx(ctx, func(tx *ent.Tx) error {
		var err error
		created, err = f.CreateDriveTx(ctx, tx, params)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create drive: %w", err)
	}
	return created, nil
}

// GetUserDrives lists the drives the actor can open: the ones they own, plus
// shared drives they hold access to (LIST on the drive root).
// Drives that are only shared inside someone's private drive appear through
// shared-with-me, not here.
func (f *FSOps) GetUserDrives(ctx context.Context, p authz.Principal) ([]*Drive, error) {
	if err := RequireActor(p); err != nil {
		return nil, err
	}

	rows, err := f.db.Drive.Query().
		Where(drive.TenantID(p.TenantID), drive.Or(drive.OwnerID(p.UserID), drive.TypeEQ(drive.TypeSHARED))).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch drives: %w", err)
	}
	ids := make([]string, len(rows))
	for i, d := range rows {
		ids[i] = d.ID // a drive's root item shares its ID
	}
	// Owned drives too: even an owner can't do everything with a private one.
	caps, err := f.authz.CapsMany(ctx, p, ids)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(d *ent.Drive) bool { return !caps[d.ID].Has(authz.CapList) })

	slices.SortFunc(rows, func(a, b *ent.Drive) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	t, err := f.db.Tenant.Get(ctx, p.TenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage limits: %w", err)
	}
	drives := make([]*Drive, 0, len(rows))
	for _, d := range rows {
		drives = append(drives, driveFromEnt(d, t, caps[d.ID]))
	}
	return drives, f.labelDrives(ctx, p.TenantID, drives)
}

func (f *FSOps) labelDrives(ctx context.Context, tenantID string, drives []*Drive) error {
	ids := make([]string, len(drives))
	for i, d := range drives {
		ids[i] = d.ID
	}
	roots, err := f.db.DriveItem.Query().Where(driveitem.IDIn(ids...), driveitem.TagIDNotNil()).
		Select(driveitem.FieldID, driveitem.FieldTagID).All(ctx)
	if err != nil {
		return fmt.Errorf("failed to load the tags of drives: %w", err)
	}
	var tagged []labeled
	for _, r := range roots {
		tagged = append(tagged, labeled{id: r.ID, ownTag: r.TagID, out: &drives[slices.Index(ids, r.ID)].Labels})
	}
	return f.label(ctx, tenantID, tagged)
}

// IsSharedDriveRoot reports whether an item is the root of a shared drive, which
// is where drive members are managed. Requires LIST on the item.
func (f *FSOps) IsSharedDriveRoot(ctx context.Context, p authz.Principal, itemID string) (bool, error) {
	if err := f.Require(ctx, p, itemID, authz.CapList); err != nil {
		return false, err
	}
	return f.db.DriveItem.Query().
		Where(driveitem.ID(itemID), driveitem.TenantID(p.TenantID), driveitem.ParentIDIsNil(),
			driveitem.HasDriveWith(drive.TypeEQ(drive.TypeSHARED))).
		Exist(ctx)
}
