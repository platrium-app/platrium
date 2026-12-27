package orchestrator

import (
	"context"
	"fmt"
	"strings"

	"entgo.io/ent/dialect/sql"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/user"
)

// StorageAdmin is how an organization's administrators see what its drives hold and limit
// it. It checks the permission itself, like UserAdmin.
type StorageAdmin struct {
	db    *db.DB
	fs    *fsops.FSOps
	users *identity.UserStore
}

func NewStorageAdmin(d *db.DB, fs *fsops.FSOps, us *identity.UserStore) *StorageAdmin {
	return &StorageAdmin{db: d, fs: fs, users: us}
}

// StorageLimits are what an organization sets for its drives. nil means unlimited.
type StorageLimits struct {
	PrivateDrives, SharedDrives *int64
	CountVersions               bool
}

// StorageSettings are the limits and what they are for.
type StorageSettings struct {
	StorageLimits
	// Total is what all drives hold together.
	Total fsops.StorageUse
}

// DriveLimitKind says where the limit of a drive comes from.
type DriveLimitKind string

const (
	LimitDefault DriveLimitKind = "DEFAULT"
	LimitCustom  DriveLimitKind = "CUSTOM"
	LimitNone    DriveLimitKind = "UNLIMITED"
)

// ManagedDrive is a drive as an administrator sees it.
type ManagedDrive struct {
	ID, Name  string
	Type      fsops.DriveType
	Owner     *ent.User // nil for a shared drive
	Storage   fsops.DriveStorage
	LimitKind DriveLimitKind
}

// DriveFilter narrows a list of drives. Zero fields match everything.
type DriveFilter struct {
	Search string
	Type   fsops.DriveType
}

// DriveCursor is the position after which a list resumes.
type DriveCursor struct {
	Used int64 // with old versions
	ID   string
}

func (a *StorageAdmin) require(ctx context.Context, p authz.Principal) error {
	return Require(ctx, a.users, p, authz.PermStorageManage)
}

// Settings returns the organization's limits.
func (a *StorageAdmin) Settings(ctx context.Context, p authz.Principal) (*StorageSettings, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	t, err := a.db.Tenant.Get(ctx, p.TenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage limits: %w", err)
	}
	total, err := a.fs.TenantStorage(ctx, a.db.Client, p.TenantID)
	if err != nil {
		return nil, err
	}
	return &StorageSettings{
		StorageLimits: StorageLimits{PrivateDrives: t.PrivateDriveQuota, SharedDrives: t.SharedDriveQuota, CountVersions: t.CountVersions},
		Total:         total,
	}, nil
}

// CheckLimit refuses a limit that would be none.
func CheckLimit(bytes *int64) error {
	if bytes != nil && *bytes <= 0 {
		return fmt.Errorf("%w: a storage limit must be more than 0 bytes", authz.ErrInvalid)
	}
	return nil
}

// UpdateSettings replaces the organization's limits.
func (a *StorageAdmin) UpdateSettings(ctx context.Context, p authz.Principal, l StorageLimits) (*StorageSettings, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	for _, limit := range []*int64{l.PrivateDrives, l.SharedDrives} {
		if err := CheckLimit(limit); err != nil {
			return nil, err
		}
	}
	err := a.db.WithTx(ctx, func(tx *ent.Tx) error {
		t, err := tx.Tenant.Get(ctx, p.TenantID)
		if err != nil {
			return err
		}
		e := audit.Event{Action: audit.StorageLimitsChanged, Item: audit.Party{Type: "organization", ID: t.ID, Name: t.Name}, Details: audit.Details{}}
		e.Details.Change("private_drives", t.PrivateDriveQuota, l.PrivateDrives)
		e.Details.Change("shared_drives", t.SharedDriveQuota, l.SharedDrives)
		e.Details.Change("count_versions", t.CountVersions, l.CountVersions)
		if len(e.Details) > 0 {
			audit.InTx(ctx, tx, e)
		}
		upd := tx.Tenant.UpdateOne(t).SetCountVersions(l.CountVersions).ClearPrivateDriveQuota().ClearSharedDriveQuota()
		if l.PrivateDrives != nil {
			upd.SetPrivateDriveQuota(*l.PrivateDrives)
		}
		if l.SharedDrives != nil {
			upd.SetSharedDriveQuota(*l.SharedDrives)
		}
		return upd.Exec(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to save the storage limits: %w", err)
	}
	return a.Settings(ctx, p)
}

// held is all that a drive holds, in SQL.
func held(s *sql.Selector) string {
	return "(" + s.C(drive.FieldStorageUsed) + " + " + s.C(drive.FieldVersionsUsed) + ")"
}

// Drives lists drives, those that hold the most first, and says whether there are more
// and how many match in all.
func (a *StorageAdmin) Drives(ctx context.Context, p authz.Principal, f DriveFilter, after *DriveCursor, limit int) (_ []*ManagedDrive, more bool, total int, err error) {
	if err := a.require(ctx, p); err != nil {
		return nil, false, 0, err
	}
	match := []predicate.Drive{drive.TenantID(p.TenantID)}
	if f.Type != "" {
		match = append(match, drive.TypeEQ(drive.Type(f.Type)))
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		match = append(match, drive.Or(
			drive.And(drive.TypeEQ(drive.TypeSHARED), drive.NameContainsFold(q)),
			drive.HasOwnerWith(user.Or(user.DisplayNameContainsFold(q), user.EmailContainsFold(q))),
		))
	}
	if total, err = a.db.Drive.Query().Where(match...).Count(ctx); err != nil {
		return nil, false, 0, fmt.Errorf("failed to count drives: %w", err)
	}
	if after != nil {
		match = append(match, func(s *sql.Selector) {
			// Not ExprP, whose placeholders Postgres doesn't know.
			compare := func(op string) *sql.Predicate {
				return sql.P(func(b *sql.Builder) { b.WriteString(held(s) + " " + op + " ").Arg(after.Used) })
			}
			s.Where(sql.Or(
				compare("<"), sql.And(compare("="), sql.GT(s.C(drive.FieldID), after.ID)),
			))
		})
	}
	rows, err := a.db.Drive.Query().Where(match...).WithOwner().WithTenant().
		Order(func(s *sql.Selector) { s.OrderExpr(sql.Expr(held(s) + " DESC")) }, drive.ByID()).
		Limit(limit + 1).All(ctx)
	if err != nil {
		return nil, false, 0, fmt.Errorf("failed to list drives: %w", err)
	}
	if more = len(rows) > limit; more {
		rows = rows[:limit]
	}
	out := make([]*ManagedDrive, len(rows))
	for i, d := range rows {
		out[i] = managedDrive(d)
	}
	return out, more, total, nil
}

// SetDriveLimit sets the limit of one drive. bytes is for LimitCustom only.
func (a *StorageAdmin) SetDriveLimit(ctx context.Context, p authz.Principal, driveID string, kind DriveLimitKind, bytes *int64) (*ManagedDrive, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	if (kind == LimitCustom) != (bytes != nil) {
		return nil, fmt.Errorf("%w: a size is needed for a limit of its own, and only then", authz.ErrInvalid)
	}
	if err := CheckLimit(bytes); err != nil {
		return nil, err
	}
	var d *ent.Drive
	err := a.db.WithTx(ctx, func(tx *ent.Tx) error {
		read := func() (err error) {
			d, err = tx.Drive.Query().Where(drive.ID(driveID), drive.TenantID(p.TenantID)).WithOwner().WithTenant().Only(ctx)
			return err
		}
		if err := read(); err != nil {
			return err
		}
		e := audit.Event{Action: audit.DriveLimitChanged, Item: audit.Party{Type: "drive", ID: d.ID, Name: d.Name}, Details: audit.Details{}}
		if d.Edges.Owner != nil {
			e.Details["owner"] = d.Edges.Owner.Email
		}
		e.Details.Change("limit", limitText(managedDrive(d).LimitKind, d.StorageQuota), limitText(kind, bytes))
		if e.Details["limit.old"] != e.Details["limit.new"] {
			audit.InTx(ctx, tx, e)
		}
		upd := tx.Drive.UpdateOneID(d.ID).SetStorageUnlimited(kind == LimitNone).ClearStorageQuota()
		if bytes != nil {
			upd.SetStorageQuota(*bytes)
		}
		if err := upd.Exec(ctx); err != nil {
			return err
		}
		return read()
	})
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: drive", authz.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to save the limit of a drive: %w", err)
	}
	a.db.Announce(ctx, driveID)
	return managedDrive(d), nil
}

// limitText is what the audit log says about the limit of a drive.
func limitText(kind DriveLimitKind, bytes *int64) string {
	if kind == LimitCustom && bytes != nil {
		return fmt.Sprint(*bytes)
	}
	return strings.ToLower(string(kind))
}

func managedDrive(d *ent.Drive) *ManagedDrive {
	kind := LimitDefault
	if d.StorageUnlimited {
		kind = LimitNone
	} else if d.StorageQuota != nil {
		kind = LimitCustom
	}
	return &ManagedDrive{
		ID: d.ID, Name: d.Name, Type: fsops.DriveType(d.Type), Owner: d.Edges.Owner,
		Storage: fsops.DriveStorageFromEnt(d, d.Edges.Tenant), LimitKind: kind,
	}
}
