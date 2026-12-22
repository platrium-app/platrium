package fsops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/predicate"
)

// Deleting for good.
//
// Nothing is deleted while somebody waits. DeleteForever only ends an item's time
// in the trash, which hides it at once, and PurgeTrash later removes the rows of
// everything whose time is up, a batch at a time.
//
// The data itself is not freed here. Each deleted version leaves a PurgedVersion
// row that says which chunks it used.

const (
	// purgeBatch bounds how many rows one purge transaction deletes from a table.
	purgeBatch = 200
	// purgeInterval is how often an engine looks for something to purge.
	purgeInterval = time.Hour
	// purgeGrace keeps the purge behind the moment an item stops being restorable,
	// so that an engine whose clock is a little slow can't restore an item that
	// another one has begun to purge.
	purgeGrace = 5 * time.Minute
)

// DeleteForever deletes items in the trash, and everything in them, for good.
// Requires DELETE on each. They are gone from the trash at once; their rows follow
// at the next purge. It returns why some could not be deleted.
func (f *FSOps) DeleteForever(ctx context.Context, p authz.Principal, itemIDs []string) (BulkErrors, error) {
	if err := checkBulk(p, itemIDs); err != nil {
		return nil, err
	}
	caps, err := f.authz.TrashCapsMany(ctx, p, itemIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return f.updateByDrive(ctx, p, itemIDs,
		func(id string) error { return denyUnlessTrashed(caps[id], authz.CapDelete) },
		func(item *ent.DriveItem) error {
			if item.TrashedAt == nil || !item.PurgeAfter.After(now) {
				return fmt.Errorf("%w: item is not in the trash", ErrNotFound)
			}
			return nil
		},
		func(upd *ent.DriveItemUpdate) { upd.SetPurgeAfter(now) })
}

// StartTrashPurger purges what is due now and then every hour, until ctx ends.
// Any number of engines may run it on the same database.
func (f *FSOps) StartTrashPurger(ctx context.Context) {
	go func() {
		tick := time.NewTicker(purgeInterval)
		defer tick.Stop()
		for {
			n, err := f.PurgeTrash(ctx, time.Now().Add(-purgeGrace))
			if err != nil && ctx.Err() == nil {
				log.Printf("trash: some items could not be purged and will be tried again: %v", err)
			}
			if n > 0 {
				log.Printf("trash: purged %d items with everything in them", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

// PurgeTrash deletes the rows of every item whose time in the trash was up at
// due, and of everything in them. It returns how many items from the trash it
// purged, not counting what was in them.
//
// It can stop at any point and be run again. An item that fails is left for the
// next run and doesn't hold up the others; the errors come back joined.
func (f *FSOps) PurgeTrash(ctx context.Context, due time.Time) (int, error) {
	purged := 0
	var failed []error
	// Read in the index's order. In the order of IDs, a database may look through
	// every item there is to find the few that are due.
	for last := (*ent.DriveItem)(nil); ; {
		q := f.db.DriveItem.Query().Where(driveitem.TrashedAtNotNil(), driveitem.PurgeAfterLTE(due.UTC()))
		if last != nil {
			q = q.Where(
				driveitem.PurgeAfterGTE(*last.PurgeAfter),
				driveitem.Or(driveitem.PurgeAfterGT(*last.PurgeAfter), driveitem.IDGT(last.ID)),
			)
		}
		rows, err := q.Order(driveitem.ByPurgeAfter(), driveitem.ByID()).Limit(purgeBatch).All(ctx)
		if err != nil {
			return purged, errors.Join(append(failed, fmt.Errorf("failed to list what is due: %w", err))...)
		}
		for _, row := range rows {
			if err := f.purgeItem(ctx, row); err != nil {
				if ctx.Err() != nil {
					return purged, ctx.Err()
				}
				failed = append(failed, fmt.Errorf("item %s: %w", row.ID, err))
				continue
			}
			purged++
		}
		if len(rows) < purgeBatch {
			return purged, errors.Join(failed...)
		}
		last = rows[len(rows)-1]
	}
}

// purgeItem deletes an item after everything in it, because a row can't go while
// others point at it. Nothing gets out of it meanwhile: it is out of reach, and
// RestoreItem refuses what is in a folder whose time is up.
func (f *FSOps) purgeItem(ctx context.Context, item *ent.DriveItem) error {
	self := driveitem.ID(item.ID)
	if item.Kind == driveitem.KindFILE {
		return f.purgeRows(ctx, item.DriveID, self)
	}
	inside := driveitem.ParentID(item.ID)
	if err := f.purgeRows(ctx, item.DriveID, inside, driveitem.KindEQ(driveitem.KindFILE)); err != nil {
		return err
	}
	for {
		// Purged folders are gone from the next page.
		folders, err := f.db.DriveItem.Query().Where(inside, driveitem.KindEQ(driveitem.KindFOLDER)).Limit(purgeBatch).All(ctx)
		if err != nil {
			return err
		}
		for _, folder := range folders {
			if err := f.purgeItem(ctx, folder); err != nil {
				return err
			}
		}
		if len(folders) < purgeBatch {
			break
		}
	}
	return f.purgeRows(ctx, item.DriveID, self)
}

// purgeRows deletes the items that match, with their versions and grants, in as
// many transactions as it takes. Each holds the drive's lock, so two engines
// purging the same items take turns.
func (f *FSOps) purgeRows(ctx context.Context, driveID string, match ...predicate.DriveItem) error {
	for more := true; more; {
		err := f.db.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
			if err := f.lockDrive(ctx, tx, driveID); err != nil {
				return err
			}
			ids, err := tx.DriveItem.Query().Where(match...).Order(driveitem.ByID()).Limit(purgeBatch).IDs(ctx)
			if err != nil || len(ids) == 0 {
				more = false
				return err
			}
			versions, err := tx.FileVersion.Query().Where(fileversion.FileIDIn(ids...)).Limit(purgeBatch).All(ctx)
			if err != nil {
				return err
			}
			if err := purgeVersions(ctx, tx, versions); err != nil {
				return err
			}
			if len(versions) == purgeBatch {
				return nil // there may be more versions, and the items wait for them
			}
			if _, err := tx.Grant.Delete().Where(grant.ResourceIDIn(ids...)).Exec(ctx); err != nil {
				return err
			}
			if _, err := tx.DriveItem.Delete().Where(driveitem.IDIn(ids...)).Exec(ctx); err != nil {
				return err
			}
			more = len(ids) == purgeBatch
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// purgeVersions deletes versions and records what their data was.
func purgeVersions(ctx context.Context, tx *ent.Tx, versions []*ent.FileVersion) error {
	if len(versions) == 0 {
		return nil
	}
	ids := make([]string, len(versions))
	records := make([]*ent.PurgedVersionCreate, len(versions))
	for i, v := range versions {
		ids[i] = v.ID
		records[i] = tx.PurgedVersion.Create().
			SetID(v.ID).
			SetTenantID(v.TenantID).
			SetChunkCount(v.ChunkCount).
			SetManifest(v.Manifest).
			SetNillableManifestID(v.ManifestID)
	}
	if err := tx.PurgedVersion.CreateBulk(records...).Exec(ctx); err != nil {
		return fmt.Errorf("failed to record purged versions: %w", err)
	}
	_, err := tx.FileVersion.Delete().Where(fileversion.IDIn(ids...)).Exec(ctx)
	return err
}
