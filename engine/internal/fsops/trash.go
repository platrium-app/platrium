package fsops

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/caarlos0/env/v11"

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

// TrashRetentionFromEnv reads TRASH_RETENTION_DAYS, how many days an item stays
// in the trash, and defaults to 30.
func TrashRetentionFromEnv() (time.Duration, error) {
	cfg := struct {
		Days int `env:"TRASH_RETENTION_DAYS" envDefault:"30"`
	}{}
	if err := env.Parse(&cfg); err != nil {
		return 0, err
	}
	if cfg.Days < 1 {
		return 0, fmt.Errorf("TRASH_RETENTION_DAYS must be at least 1, got %d", cfg.Days)
	}
	return time.Duration(cfg.Days) * 24 * time.Hour, nil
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

// TrashItem puts a file or folder in its drive's trash. Requires TRASH. Everyone
// loses access to it and to everything in it. It returns the folder it was in.
func (f *FSOps) TrashItem(ctx context.Context, p authz.Principal, itemID string) (parentID string, err error) {
	if err := f.Require(ctx, p, itemID, authz.CapTrash); err != nil {
		return "", err
	}
	err = f.db.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
		item, err := f.lockItem(ctx, tx, p.TenantID, itemID)
		if err != nil {
			return err
		}
		if item.ParentID == nil {
			return fmt.Errorf("%w: a drive cannot be put in the trash", ErrInvalid)
		}
		if item.TrashedAt != nil {
			return fmt.Errorf("%w: item not found", ErrNotFound)
		}
		parentID = *item.ParentID
		now := time.Now().UTC()
		return tx.DriveItem.UpdateOne(item).
			SetTrashedAt(now).
			SetTrashedBy(p.UserID).
			SetPurgeAfter(now.Add(f.TrashRetention)).
			Exec(ctx)
	})
	return parentID, err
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
	// Without TRASH the item isn't in their trash at all, so don't confirm it exists.
	if !caps[itemID].Has(authz.CapTrash) {
		return fmt.Errorf("%w: item is not in the trash", ErrNotFound)
	}
	return DenyUnless(caps[itemID], need, "item")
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
