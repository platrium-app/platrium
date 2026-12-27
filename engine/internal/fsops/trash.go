package fsops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
)

// The trash.
//
// Deleting an item marks that one row, however much is under it. The authorizer
// walks an item's ancestors on every check, so the mark takes everything below
// out of reach at once, and taking it off brings everything back, shares
// included. Nothing is copied, moved or rewritten.
//
// An item goes through TrashCapsMany while it is in the trash, and only the
// functions in this file ask for that.

// DefaultTrashRetention is how long an item stays in the trash unless configured.
const DefaultTrashRetention = 30 * 24 * time.Hour

// TrashConfig is the configuration of the trash.
type TrashConfig struct {
	RetentionDays int `env:"TRASH_RETENTION_DAYS" envDefault:"30" help:"How many days something stays in the trash."`
}

// Check returns what is wrong with the settings.
func (c TrashConfig) Check() []string {
	if c.RetentionDays < 1 {
		return []string{fmt.Sprintf("TRASH_RETENTION_DAYS=%d is too low. It must be at least 1.", c.RetentionDays)}
	}
	return nil
}

// Retention is how long an item stays in the trash.
func (c TrashConfig) Retention() time.Duration {
	return time.Duration(c.RetentionDays) * 24 * time.Hour
}

// trashVisible is what someone can still do with an item in the trash. Opening
// or changing it takes restoring it first.
const trashVisible = authz.CapList | authz.CapView | authz.CapTrash | authz.CapDelete

// TrashedItem is an item in a drive's trash.
type TrashedItem struct {
	Item      *DriveItemRecord
	TrashedAt time.Time
	// TrashedBy is the ID of the user who deleted it.
	TrashedBy string
	// PurgeAfter is when its time in the trash is up.
	PurgeAfter time.Time
}

// changeAt runs a change in the drive that an item is in (see db.ChangeDrive).
func (f *FSOps) changeAt(ctx context.Context, tenantID, itemID string, fn func(ctx context.Context, tx *ent.Tx) error) error {
	// The drive of an item never changes.
	row, err := f.db.DriveItem.Query().
		Where(driveitem.ID(itemID), driveitem.TenantID(tenantID)).
		Select(driveitem.FieldDriveID).
		Only(ctx)
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: item not found", ErrNotFound)
	}
	if err != nil {
		return err
	}
	err = f.db.ChangeDrive(ctx, row.DriveID, fn)
	if errors.Is(err, ErrForbidden) {
		audit.RefuseItem(ctx, f.db.Client, itemID, err)
	}
	return err
}

// changeItem is changeAt for a change to the item itself. fn gets the item as it is
// under the drive's lock.
func (f *FSOps) changeItem(ctx context.Context, tenantID, itemID string, fn func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error) error {
	return f.changeAt(ctx, tenantID, itemID, func(ctx context.Context, tx *ent.Tx) error {
		item, err := tx.DriveItem.Query().Where(driveitem.ID(itemID), driveitem.TenantID(tenantID)).Only(ctx)
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: item not found", ErrNotFound)
		}
		if err != nil {
			return err
		}
		return fn(ctx, tx, item)
	})
}

// TrashItem is TrashItems for one item. It returns the folder it was in.
func (f *FSOps) TrashItem(ctx context.Context, p authz.Principal, itemID string) (parentID string, err error) {
	parents, failed, err := f.TrashItems(ctx, p, []string{itemID})
	if err != nil {
		return "", err
	}
	return parents[itemID], failed[itemID]
}

// TrashItems puts files and folders in their drives' trash. Requires TRASH on
// each. Everyone loses access to them and to everything in them. It returns the
// folder each was in, and why the others could not be deleted.
func (f *FSOps) TrashItems(ctx context.Context, p authz.Principal, itemIDs []string) (parents map[string]string, failed BulkErrors, err error) {
	if err := checkBulk(p, itemIDs); err != nil {
		return nil, nil, err
	}
	caps, err := f.authz.CapsMany(ctx, p, itemIDs)
	if err != nil {
		return nil, nil, err
	}
	parents = make(map[string]string, len(itemIDs))
	failed, err = f.updateByDrive(ctx, p, audit.ItemTrashed, itemIDs,
		func(id string) error { return f.Deny(ctx, id, caps[id], authz.CapTrash, "item") },
		func(item *ent.DriveItem) error {
			if item.ParentID == nil {
				return fmt.Errorf("%w: a drive cannot be put in the trash", ErrInvalid)
			}
			if item.TrashedAt != nil {
				return fmt.Errorf("%w: item not found", ErrNotFound)
			}
			parents[item.ID] = *item.ParentID
			return nil
		},
		func(upd *ent.DriveItemUpdate) {
			upd.SetTrashedAt(time.Now().UTC()).SetTrashedBy(p.UserID)
		})
	return parents, failed, err
}

// ListTrash lists what is in a drive's trash and the actor could restore, with
// cursor pagination. Requires TRASH on each item; the others are left out, so a
// drive the actor has no part in looks empty.
//
// Only items that were deleted themselves are listed, not what is inside them.
func (f *FSOps) ListTrash(ctx context.Context, p authz.Principal, driveID string, limit int, after string) ([]*TrashedItem, error) {
	if err := RequireActor(p); err != nil {
		return nil, err
	}
	batch := max(limit, listBatch)
	out := make([]*TrashedItem, 0, limit)
	for cursor := after; len(out) < limit; {
		q := f.db.DriveItem.Query().Where(
			driveitem.TenantID(p.TenantID), driveitem.DriveID(driveID),
			driveitem.TrashedAtNotNil(), driveitem.DeleteInitiatedAtIsNil(),
		)
		if cursor != "" {
			q = q.Where(driveitem.IDGT(cursor))
		}
		rows, err := q.Order(driveitem.ByID()).Limit(batch).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list trash: %w", err)
		}
		if len(rows) == 0 {
			break
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		caps, err := f.authz.TrashCapsMany(ctx, p, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if len(out) < limit && caps[r.ID].Has(authz.CapTrash) {
				out = append(out, f.trashedFromEnt(r, caps[r.ID]))
			}
		}
		cursor = rows[len(rows)-1].ID
		if len(rows) < batch {
			break
		}
	}
	records := make([]*DriveItemRecord, len(out))
	for i, it := range out {
		records[i] = it.Item
	}
	return out, f.label(ctx, p.TenantID, labelRecords(records...))
}

func (f *FSOps) trashedFromEnt(r *ent.DriveItem, caps authz.Capability) *TrashedItem {
	out := &TrashedItem{Item: recordFromEnt(r, caps&trashVisible), TrashedAt: *r.TrashedAt, PurgeAfter: r.TrashedAt.Add(f.TrashRetention)}
	if r.TrashedBy != nil {
		out.TrashedBy = *r.TrashedBy
	}
	return out
}

// requireTrashed checks that an item is in the trash and that p holds need on it.
func (f *FSOps) requireTrashed(ctx context.Context, p authz.Principal, itemID string, need authz.Capability) error {
	if err := RequireActor(p); err != nil {
		return err
	}
	caps, err := f.authz.TrashCapsMany(ctx, p, []string{itemID})
	if err != nil {
		return err
	}
	return f.denyTrashed(ctx, itemID, caps[itemID], need)
}

// denyTrashed is Deny for what TrashCapsMany returned.
func (f *FSOps) denyTrashed(ctx context.Context, itemID string, caps, need authz.Capability) error {
	// Without TRASH the item isn't in their trash at all, so don't confirm it exists.
	if !caps.Has(authz.CapTrash) {
		err := fmt.Errorf("%w: item is not in the trash", ErrNotFound)
		audit.RefuseItem(ctx, f.db.Client, itemID, err)
		return err
	}
	return f.Deny(ctx, itemID, caps, need, "item")
}

// restoreTarget is where a trashed item goes back to.
type restoreTarget struct {
	parentID string
	// moved is true when the item's own folder is in the trash, so it goes to the
	// nearest folder above that isn't.
	moved bool
	// restricted is true when a folder it leaves did not inherit access. The item
	// then must not start inheriting it either, or people who were kept out of
	// that folder would see what was in it.
	restricted bool
}

func (f *FSOps) restoreTarget(ctx context.Context, q rawQuerier, items *ent.DriveItemClient, tenantID string, item *ent.DriveItem) (restoreTarget, error) {
	chain, err := f.ancestorIDs(ctx, q, tenantID, item.ID)
	if err != nil {
		return restoreTarget{}, err
	}
	if len(chain) < 2 {
		return restoreTarget{}, fmt.Errorf("%w: item is not in the trash", ErrNotFound) // it was purged just now
	}
	above := chain[1:] // nearest first
	rows, err := items.Query().Where(driveitem.IDIn(above...), driveitem.TenantID(tenantID)).All(ctx)
	if err != nil {
		return restoreTarget{}, err
	}
	byID := make(map[string]*ent.DriveItem, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	// Everything up to the highest folder in the trash is out of reach.
	first := 0
	for i, id := range above {
		if r := byID[id]; r != nil && r.TrashedAt != nil {
			// The purge may have begun on what is in there.
			if r.DeleteInitiatedAt != nil {
				return restoreTarget{}, fmt.Errorf("%w: the folder this was in was deleted for good", ErrConflict)
			}
			first = i + 1
		}
	}
	if first >= len(above) {
		return restoreTarget{}, fmt.Errorf("item %s has no folder outside the trash", item.ID)
	}
	return restoreTarget{
		parentID: above[first],
		moved:    first > 0,
		restricted: slices.ContainsFunc(above[:first], func(id string) bool {
			return byID[id] != nil && !byID[id].InheritPerms
		}),
	}, nil
}

// RestoreItem takes an item out of the trash, back to the folder it was in.
// Requires TRASH. If that folder is in the trash too, the item goes to the
// nearest one above that isn't, which also requires CREATE there. It stays as confidential
// as it was.
//
// It is not found once its deletion for good was initiated. That happens under
// the same lock, so an item is either restored whole or deleted whole.
func (f *FSOps) RestoreItem(ctx context.Context, p authz.Principal, itemID string) (*DriveItemRecord, error) {
	if err := f.requireTrashed(ctx, p, itemID, authz.CapTrash); err != nil {
		return nil, err
	}
	item, err := f.db.DriveItem.Query().Where(driveitem.ID(itemID), driveitem.TenantID(p.TenantID)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: item is not in the trash", ErrNotFound)
		}
		return nil, err
	}
	planned, err := f.restoreTarget(ctx, f.db, f.db.DriveItem, p.TenantID, item)
	if err != nil {
		return nil, err
	}
	if planned.moved {
		caps, err := f.authz.Caps(ctx, p, planned.parentID)
		if err != nil {
			return nil, err
		}
		if !caps.Has(authz.CapCreate) {
			return nil, fmt.Errorf("%w: the folder this was in is in the trash, so restore that folder first", ErrConflict)
		}
	}

	err = f.changeItem(ctx, p.TenantID, itemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		if item.TrashedAt == nil || item.DeleteInitiatedAt != nil {
			return fmt.Errorf("%w: item is not in the trash", ErrNotFound)
		}
		target, err := f.restoreTarget(ctx, tx, tx.DriveItem, p.TenantID, item)
		if err != nil {
			return err
		}
		if target != planned {
			return fmt.Errorf("%w: the folder this was in just changed, try again", ErrConflict)
		}
		upd := tx.DriveItem.UpdateOne(item).ClearTrashedAt().ClearTrashedBy()
		if target.moved {
			upd.SetParentID(target.parentID)
			keep, err := f.tagToKeep(ctx, tx, p.TenantID, item.ID, target.parentID)
			if err != nil {
				return err
			}
			if keep != nil {
				upd.SetTagID(keep.ID)
			}
		}
		if target.restricted {
			upd.SetInheritPerms(false)
		}
		folder, err := tx.DriveItem.Get(ctx, target.parentID)
		if err != nil {
			return err
		}
		if err := audit.Items(ctx, tx, audit.ItemRestored, inFolder(folder), item); err != nil {
			return err
		}
		return upd.Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	return f.GetItem(ctx, p, itemID)
}

// RestoreItems is RestoreItem for several items. It returns why some could not
// be restored.
func (f *FSOps) RestoreItems(ctx context.Context, p authz.Principal, itemIDs []string) (failed BulkErrors, err error) {
	if err := checkBulk(p, itemIDs); err != nil {
		return nil, err
	}
	// Outermost first. Otherwise an item whose folder is restored along with it
	// would leave that folder.
	depth := make(map[string]int, len(itemIDs))
	for _, id := range itemIDs {
		chain, err := f.ancestorIDs(ctx, f.db, p.TenantID, id)
		if err != nil {
			return nil, err
		}
		depth[id] = len(chain)
	}
	ids := slices.SortedFunc(maps.Keys(depth), func(a, b string) int {
		return cmp.Or(depth[a]-depth[b], strings.Compare(a, b))
	})

	failed = BulkErrors{}
	for _, id := range ids {
		if _, err := f.RestoreItem(ctx, p, id); err != nil {
			failed[id] = err
		}
	}
	return failed, ctx.Err()
}
