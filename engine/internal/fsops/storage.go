package fsops

import (
	"context"
	"fmt"

	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/tenant"
)

// How much drives hold, and how much they may.
//
// A drive has two numbers: storage_used for the current versions of its files, and
// versions_used for the older ones. They change in the transaction that writes or
// deletes the versions, under the drive's lock. So they are always the sums over the
// rows. What adds something takes a Storage, which knows the limits.

// saveSlack is how far a save of an existing file may go past a limit, as a part of it,
// so that nobody loses work in an editor over a few bytes.
const saveSlack = 0.05

// StorageUse is how much something holds, and its limit.
type StorageUse struct {
	Used  int64
	Limit *int64 // nil means unlimited
}

// fits reports whether it may hold this much more.
func (u StorageUse) fits(more int64, slack float64) bool {
	return u.Limit == nil || more <= 0 || u.Used+more <= *u.Limit+int64(float64(*u.Limit)*slack)
}

// TenantLimit reads how much all drives of a tenant may hold together. nil means unlimited.
type TenantLimit func(ctx context.Context, c *ent.Client, tenantID string) (*int64, error)

// TenantStorage is how much all drives of a tenant hold together, with old versions, and
// how much they may.
func (f *FSOps) TenantStorage(ctx context.Context, c *ent.Client, tenantID string) (StorageUse, error) {
	var use StorageUse
	if f.TenantLimit != nil {
		var err error
		if use.Limit, err = f.TenantLimit(ctx, c, tenantID); err != nil {
			return use, fmt.Errorf("failed to read the organization's storage limit: %w", err)
		}
	}
	used, err := StorageByTenant(ctx, c, tenantID)
	use.Used = used[tenantID]
	return use, err
}

// StorageByTenant adds up what the drives of tenants hold, with old versions.
func StorageByTenant(ctx context.Context, c *ent.Client, tenantIDs ...string) (map[string]int64, error) {
	var rows []struct {
		TenantID string `json:"tenant_id"`
		Used     int64  `json:"used"`
		Versions int64  `json:"versions"`
	}
	err := c.Drive.Query().Where(drive.TenantIDIn(tenantIDs...)).GroupBy(drive.FieldTenantID).
		Aggregate(ent.As(ent.Sum(drive.FieldStorageUsed), "used"), ent.As(ent.Sum(drive.FieldVersionsUsed), "versions")).
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to add up the storage of drives: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.TenantID] = r.Used + r.Versions
	}
	return out, nil
}

// DriveStorage is what a drive holds, as people see it.
type DriveStorage struct {
	Used     int64 // the current versions of its files, with those in the trash
	Versions int64 // the older ones
	Limit    *int64
	// CountsVersions is true if the older ones count toward the limit.
	CountsVersions bool
}

// DriveStorageFromEnt needs the drive's tenant, which has the limits it may go by.
func DriveStorageFromEnt(d *ent.Drive, t *ent.Tenant) DriveStorage {
	return DriveStorage{Used: d.StorageUsed, Versions: d.VersionsUsed, Limit: driveLimit(d, t), CountsVersions: t.CountVersions}
}

// Storage says whether there is room in some drives of a tenant, and adds up what was put
// there. In a transaction that changes them it is exact, because they are locked.
type Storage struct {
	drives map[string]*driveStorage
	tenant StorageUse
	// countVersions is true if old versions count toward the limit of a drive.
	countVersions bool
}

type driveStorage struct {
	StorageUse
	added, addedVersions int64
}

// Storage reads how much room there is in these drives.
func (f *FSOps) Storage(ctx context.Context, c *ent.Client, tenantID string, driveIDs ...string) (*Storage, error) {
	t, err := c.Tenant.Query().Where(tenant.ID(tenantID)).Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage limits: %w", err)
	}
	drives, err := c.Drive.Query().Where(drive.IDIn(driveIDs...), drive.TenantID(tenantID)).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage of drives: %w", err)
	}
	s := &Storage{drives: map[string]*driveStorage{}, countVersions: t.CountVersions}
	for _, d := range drives {
		use := StorageUse{Used: d.StorageUsed, Limit: driveLimit(d, t)}
		if t.CountVersions {
			use.Used += d.VersionsUsed
		}
		s.drives[d.ID] = &driveStorage{StorageUse: use}
	}
	if f.TenantLimit != nil {
		if s.tenant, err = f.TenantStorage(ctx, c, tenantID); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// driveLimit is the limit that applies to a drive. nil means unlimited.
func driveLimit(d *ent.Drive, t *ent.Tenant) *int64 {
	switch {
	case d.StorageUnlimited:
		return nil
	case d.StorageQuota != nil:
		return d.StorageQuota
	case d.Type == drive.TypeSHARED:
		return t.SharedDriveQuota
	default:
		return t.PrivateDriveQuota
	}
}

// AddFile counts a new file, or fails with ErrStorageFull and leaves everything as it was.
func (s *Storage) AddFile(driveID string, size int64) error {
	return s.add(driveID, size, 0, 0)
}

// AddVersion is AddFile for a new version of a file. Its current one, of the given size,
// becomes an old one. One that isn't bigger always fits.
func (s *Storage) AddVersion(driveID string, current, size int64) error {
	slack := saveSlack
	if size <= current {
		slack = -1
	}
	return s.add(driveID, size-current, current, slack)
}

// add takes the growth of the two numbers. A negative slack means that it fits in any case.
func (s *Storage) add(driveID string, used, versions int64, slack float64) error {
	d := s.drives[driveID]
	if d == nil {
		return fmt.Errorf("%w: drive not found", ErrNotFound)
	}
	more := used
	if s.countVersions {
		more += versions
	}
	if slack >= 0 {
		if !d.fits(more, slack) {
			return fmt.Errorf("%w: there is not enough space left in the drive", ErrStorageFull)
		}
		if !s.tenant.fits(used+versions, slack) {
			return fmt.Errorf("%w: your organization has not enough space left", ErrStorageFull)
		}
	}
	d.Used += more
	d.added += used
	d.addedVersions += versions
	s.tenant.Used += used + versions
	return nil
}

// Save writes what was added to the drives.
func (s *Storage) Save(ctx context.Context, tx *ent.Tx) error {
	for id, d := range s.drives {
		if err := addStorage(ctx, tx, id, d.added, d.addedVersions); err != nil {
			return err
		}
		d.added, d.addedVersions = 0, 0
	}
	return nil
}

func addStorage(ctx context.Context, tx *ent.Tx, driveID string, used, versions int64) error {
	if used == 0 && versions == 0 {
		return nil
	}
	if err := tx.Drive.UpdateOneID(driveID).AddStorageUsed(used).AddVersionsUsed(versions).Exec(ctx); err != nil {
		return fmt.Errorf("failed to count the storage of the drive: %w", err)
	}
	return nil
}

// freeStorage takes versions that are about to be deleted off the numbers of their drive.
func freeStorage(ctx context.Context, tx *ent.Tx, versions []*ent.FileVersion) error {
	sizes := make(map[string]int64, len(versions))
	files := make([]string, len(versions))
	total := int64(0)
	for i, v := range versions {
		files[i], sizes[v.ID] = v.FileID, v.Size
		total += v.Size
	}
	items, err := tx.DriveItem.Query().Where(driveitem.IDIn(files...)).
		Select(driveitem.FieldID, driveitem.FieldDriveID, driveitem.FieldCurrentVersionID).All(ctx)
	if err != nil || len(items) == 0 {
		return err
	}
	current := int64(0)
	for _, it := range items { // all in the drive that is locked
		if it.CurrentVersionID != nil {
			current += sizes[*it.CurrentVersionID]
		}
	}
	return addStorage(ctx, tx, items[0].DriveID, -current, current-total)
}
