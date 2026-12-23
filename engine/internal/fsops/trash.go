package fsops

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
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
	// PurgeAfter is when it is deleted for good.
	PurgeAfter time.Time
}

// lockItem takes the lock that structural changes to a drive share, and returns
// the item as it is under that lock. The transaction must be READ COMMITTED, so
// that it sees what the previous holder committed.
func (f *FSOps) lockItem(ctx context.Context, tx *ent.Tx, tenantID, itemID string) (*ent.DriveItem, error) {
	read := func() (*ent.DriveItem, error) {
		item, err := tx.DriveItem.Query().
			Where(driveitem.ID(itemID), driveitem.TenantID(tenantID)).
			Only(ctx)
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: item not found", ErrNotFound)
		}
		return item, err
	}
	item, err := read()
	if err != nil {
		return nil, err
	}
	if err := f.lockDrive(ctx, tx, item.DriveID); err != nil {
		return nil, err
	}
	return read() // a concurrent change may have altered what we saw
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
	failed, err = f.updateByDrive(ctx, p, itemIDs,
		func(id string) error { return DenyUnless(caps[id], authz.CapTrash, "item") },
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
			now := time.Now().UTC()
			upd.SetTrashedAt(now).SetTrashedBy(p.UserID).SetPurgeAfter(now.Add(f.TrashRetention))
		})
	return parents, failed, err
}

// lockDrive takes the lock that structural changes to a drive share.
func (f *FSOps) lockDrive(ctx context.Context, tx *ent.Tx, driveID string) error {
	q := tx.Drive.Query().Where(drive.ID(driveID))
	if f.db.RowLocks() {
		q = q.ForUpdate()
	}
	if _, err := q.Only(ctx); err != nil {
		return fmt.Errorf("failed to lock drive: %w", err)
	}
	return nil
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
			driveitem.TrashedAtNotNil(), driveitem.PurgeAfterGT(time.Now().UTC()),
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
				out = append(out, trashedFromEnt(r, caps[r.ID]))
			}
		}
		cursor = rows[len(rows)-1].ID
		if len(rows) < batch {
			break
		}
	}
	return out, nil
}

func trashedFromEnt(r *ent.DriveItem, caps authz.Capability) *TrashedItem {
	out := &TrashedItem{Item: recordFromEnt(r, caps&trashVisible), TrashedAt: *r.TrashedAt, PurgeAfter: *r.PurgeAfter}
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
	return denyUnlessTrashed(caps[itemID], need)
}

// denyUnlessTrashed is DenyUnless for what TrashCapsMany returned.
func denyUnlessTrashed(caps, need authz.Capability) error {
	// Without TRASH the item isn't in their trash at all, so don't confirm it exists.
	if !caps.Has(authz.CapTrash) {
		return fmt.Errorf("%w: item is not in the trash", ErrNotFound)
	}
	return DenyUnless(caps, need, "item")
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
		return restoreTarget{}, fmt.Errorf("item %s has no folder", item.ID)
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
			if !r.PurgeAfter.After(time.Now()) {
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
// nearest one above that isn't, which also requires CREATE there.
//
// It is not found once its time in the trash is up, even if it has not been
// deleted yet, so a purge and a restore never race.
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

	err = f.db.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
		item, err := f.lockItem(ctx, tx, p.TenantID, itemID)
		if err != nil {
			return err
		}
		if item.TrashedAt == nil || !item.PurgeAfter.After(time.Now()) {
			return fmt.Errorf("%w: item is not in the trash", ErrNotFound)
		}
		target, err := f.restoreTarget(ctx, tx, tx.DriveItem, p.TenantID, item)
		if err != nil {
			return err
		}
		if target != planned {
			return fmt.Errorf("%w: the folder this was in just changed, try again", ErrConflict)
		}
		upd := tx.DriveItem.UpdateOne(item).ClearTrashedAt().ClearTrashedBy().ClearPurgeAfter()
		if target.moved {
			upd.SetParentID(target.parentID)
		}
		if target.restricted {
			upd.SetInheritPerms(false)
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
