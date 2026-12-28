package fsops

import (
	"context"
	"fmt"
	"slices"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
)

// MaxBulk is how many items one call may change.
const MaxBulk = 200

// BulkErrors says, by item ID, why items in a bulk call were left as they were.
// The others were changed.
type BulkErrors map[string]error

func checkBulk(p authz.Principal, itemIDs []string) error {
	if err := RequireActor(p); err != nil {
		return err
	}
	if len(itemIDs) > MaxBulk {
		return fmt.Errorf("%w: at most %d items at a time", ErrInvalid, MaxBulk)
	}
	return nil
}

// updateByDrive puts many items in the trash or deletes them for good, in one
// transaction for each drive they are in, holding that drive's lock. allowed is asked before that, and
// check with each item as it is under the lock. An item that either refuses is
// left out and doesn't hold up the others.
func (f *FSOps) updateByDrive(
	ctx context.Context, p authz.Principal, action audit.Action, itemIDs []string,
	allowed func(id string) error, check func(*ent.DriveItem) error, change func(*ent.DriveItemUpdate),
) (BulkErrors, error) {
	failed := BulkErrors{}
	var ids []string
	for _, id := range itemIDs {
		if err := allowed(id); err != nil {
			failed[id] = err
		} else {
			ids = append(ids, id)
		}
	}
	rows, err := f.db.DriveItem.Query().Where(driveitem.IDIn(ids...), driveitem.TenantID(p.TenantID)).All(ctx)
	if err != nil {
		return nil, err
	}
	byDrive := map[string][]string{}
	for _, r := range rows {
		byDrive[r.DriveID] = append(byDrive[r.DriveID], r.ID)
	}

	for driveID, inDrive := range byDrive {
		refused := BulkErrors{}
		err := f.db.ChangeDrive(ctx, driveID, func(ctx context.Context, tx *ent.Tx) error {
			clear(refused) // the transaction may be tried again
			rows, err := tx.DriveItem.Query().Where(driveitem.IDIn(inDrive...), driveitem.TenantID(p.TenantID)).All(ctx)
			if err != nil {
				return err
			}
			var ok []string
			var changed []*ent.DriveItem
			for _, r := range rows {
				if err := check(r); err != nil {
					refused[r.ID] = err
				} else {
					ok, changed = append(ok, r.ID), append(changed, r)
				}
			}
			if len(ok) == 0 {
				return db.ErrNothingChanged
			}
			if err := audit.Items(ctx, tx, action, nil, changed...); err != nil {
				return err
			}
			upd := tx.DriveItem.Update().Where(driveitem.IDIn(ok...))
			change(upd)
			return upd.Exec(ctx)
		})
		for _, id := range inDrive {
			if err != nil {
				failed[id] = err
			} else if refused[id] != nil {
				failed[id] = refused[id]
			}
		}
	}
	// Those that went away since they were checked.
	for _, id := range ids {
		if !slices.ContainsFunc(rows, func(r *ent.DriveItem) bool { return r.ID == id }) {
			failed[id] = fmt.Errorf("%w: item not found", ErrNotFound)
		}
	}
	return failed, ctx.Err()
}
