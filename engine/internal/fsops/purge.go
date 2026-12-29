package fsops

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/predicate"
)

// Deleting for good.
//
// It takes two steps, because a big folder can't go at once. First the item gets
// its delete_initiated_at, which hides it and rules out restoring it. DeleteForever
// does that, and PurgeTrash for what has been in the trash for too long. Then
// PurgeTrash removes the rows, a batch at a time, and the item's own row last. A job
// of the background worker calls it every hour, and after DeleteForever.
//
// The data itself is not freed here. Each deleted version leaves a PurgedVersion
// row that says which chunks it used.

// purgeBatch bounds how many rows one purge transaction deletes from a table.
const purgeBatch = 200

// DeleteForever deletes items in the trash, and everything in them, for good.
// Requires DELETE on each. They are gone from the trash at once; their rows stay
// until they are purged. It returns why some could not be deleted.
func (f *FSOps) DeleteForever(ctx context.Context, p authz.Principal, itemIDs []string) (BulkErrors, error) {
	if err := checkBulk(p, itemIDs); err != nil {
		return nil, err
	}
	caps, err := f.authz.TrashCapsMany(ctx, p, itemIDs)
	if err != nil {
		return nil, err
	}
	failures, err := f.updateByDrive(ctx, p, audit.ItemDeleted, itemIDs,
		func(id string) error { return f.denyTrashed(ctx, id, caps[id], authz.CapDelete) },
		func(item *ent.DriveItem) error {
			if item.TrashedAt == nil || item.DeleteInitiatedAt != nil {
				return fmt.Errorf("%w: item is not in the trash", ErrNotFound)
			}
			return nil
		},
		func(upd *ent.DriveItemUpdate) { upd.SetDeleteInitiatedAt(time.Now().UTC()) })
	if err == nil && len(failures) < len(itemIDs) && f.DeletedForever != nil {
		f.DeletedForever(ctx)
	}
	return failures, err
}

// PurgeTrash deletes the rows of every item that was deleted for good or has been
// in the trash for too long, and of everything in them. It returns how many items
// from the trash it purged, not counting what was in them.
//
// It can stop at any point and be run again. An item that fails is left for the
// next run and doesn't hold up the others; the errors come back joined.
func (f *FSOps) PurgeTrash(ctx context.Context) (int, error) {
	purged := 0
	var failed []error
	if err := f.initiateExpired(ctx); err != nil {
		failed = append(failed, err)
	}
	// Read in the index's order. In the order of IDs, a database may look through
	// every item there is to find the few that are to go.
	for last := (*ent.DriveItem)(nil); ; {
		q := f.db.DriveItem.Query().Where(driveitem.DeleteInitiatedAtNotNil())
		if last != nil {
			q = q.Where(
				driveitem.DeleteInitiatedAtGTE(*last.DeleteInitiatedAt),
				driveitem.Or(driveitem.DeleteInitiatedAtGT(*last.DeleteInitiatedAt), driveitem.IDGT(last.ID)),
			)
		}
		rows, err := q.Order(driveitem.ByDeleteInitiatedAt(), driveitem.ByID()).Limit(purgeBatch).All(ctx)
		if err != nil {
			return purged, errors.Join(append(failed, fmt.Errorf("failed to list what to purge: %w", err))...)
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
			f.db.Announce(ctx, row.DriveID) // more storage is free
		}
		if len(rows) < purgeBatch {
			return purged, errors.Join(failed...)
		}
		last = rows[len(rows)-1]
	}
}

// initiateExpired marks what has been in the trash for too long as being deleted
// for good. Under the drive's lock it can't be restored at the same time, and what
// was restored just before is no longer in the trash.
func (f *FSOps) initiateExpired(ctx context.Context) error {
	now := time.Now().UTC()
	expired := driveitem.And(driveitem.TrashedAtLTE(now.Add(-f.TrashRetention)), driveitem.DeleteInitiatedAtIsNil())
	drives, err := f.db.DriveItem.Query().Where(expired).GroupBy(driveitem.FieldDriveID).Strings(ctx)
	if err != nil {
		return fmt.Errorf("failed to list what expired: %w", err)
	}
	var failed []error
	for _, driveID := range drives {
		for more := true; more; {
			err := f.db.ChangeDrive(ctx, driveID, func(ctx context.Context, tx *ent.Tx) error {
				items, err := tx.DriveItem.Query().Where(driveitem.DriveID(driveID), expired).Limit(purgeBatch).All(ctx)
				if err != nil {
					return err
				}
				if more = len(items) == purgeBatch; len(items) == 0 {
					return db.ErrNothingChanged
				}
				if err := audit.Items(ctx, tx, audit.ItemDeleted, audit.Details{"why": "it was in the trash for too long"}, items...); err != nil {
					return err
				}
				root, err := tx.DriveItem.Get(ctx, driveID)
				if err != nil {
					return err
				}
				if err := audit.Items(ctx, tx, audit.TrashExpired, audit.Details{"items": strconv.Itoa(len(items))}, root); err != nil {
					return err
				}
				ids := make([]string, len(items))
				for i, item := range items {
					ids[i] = item.ID
				}
				return tx.DriveItem.Update().Where(driveitem.IDIn(ids...)).SetDeleteInitiatedAt(now).Exec(ctx)
			})
			if err != nil {
				failed = append(failed, fmt.Errorf("drive %s: %w", driveID, err))
				break
			}
		}
	}
	return errors.Join(failed...)
}

// purgeItem deletes an item after everything in it, because a row can't go while
// others point at it. Nothing gets out of it meanwhile: it is out of reach, and
// RestoreItem refuses what is in a folder that is being deleted.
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
		err := f.db.LockDrive(ctx, driveID, func(ctx context.Context, tx *ent.Tx) error {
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

// purgeVersions deletes versions of files in one drive, and records what their data was.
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
			SetNillableManifestID(v.ManifestID).
			SetNillableThumbnail(v.Thumbnail)
	}
	if err := freeStorage(ctx, tx, versions); err != nil {
		return err
	}
	if err := tx.PurgedVersion.CreateBulk(records...).Exec(ctx); err != nil {
		return fmt.Errorf("failed to record purged versions: %w", err)
	}
	_, err := tx.FileVersion.Delete().Where(fileversion.IDIn(ids...)).Exec(ctx)
	return err
}
