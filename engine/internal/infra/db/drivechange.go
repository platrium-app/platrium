package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"platrium/internal/apperr"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
)

// Every change in a drive goes through ChangeDrive or ChangeDrives. They raise the
// drive's generation, which takes the drive's row lock until the transaction ends.
// So changes in one drive happen one at a time, their generations become visible in
// order, and a reader that has seen generation 7 has not missed anything up to 7.
//
// Each changed item is marked with the new generation. That is how the change feed
// finds it. Hooks on the client refuse to write items, versions and grants in any
// other way (see guardDrives), so a new operation can't forget it.
//
// The drive is always locked first, before anything in it is read or written.

// ErrNothingChanged is what fn returns when it turns out that there is nothing to do.
// The generation then stays as it is, and the call succeeds.
var ErrNothingChanged = errors.New("nothing changed")

// ChangeDrive runs fn in a transaction that changes something in a drive. gen is the
// drive's new generation, and fn sets it on every item it changes. fn must use the
// context it is given.
func (d *DB) ChangeDrive(ctx context.Context, driveID string, fn func(ctx context.Context, tx *ent.Tx, gen int64) error) error {
	return d.ChangeDrives(ctx, []string{driveID}, func(ctx context.Context, tx *ent.Tx, gens map[string]int64) error {
		return fn(ctx, tx, gens[driveID])
	})
}

// ChangeDrives is ChangeDrive for several drives at once. gens has the new generation
// of each.
func (d *DB) ChangeDrives(ctx context.Context, driveIDs []string, fn func(ctx context.Context, tx *ent.Tx, gens map[string]int64) error) error {
	// Always in the same order, or two calls could wait for each other.
	ids := slices.Compact(slices.Sorted(slices.Values(driveIDs)))
	return d.inDrives(ctx, func(ctx context.Context, tx *ent.Tx, c *driveChange) error {
		for _, id := range ids {
			n, err := tx.Drive.Update().Where(drive.ID(id)).AddGeneration(1).Save(ctx)
			if err != nil {
				return fmt.Errorf("failed to raise the drive's generation: %w", err)
			}
			if n == 0 {
				return fmt.Errorf("%w: drive not found", apperr.ErrNotFound)
			}
			row, err := tx.Drive.Query().Where(drive.ID(id)).Select(drive.FieldGeneration).Only(ctx)
			if err != nil {
				return err
			}
			c.gens[id] = row.Generation
		}
		return fn(ctx, tx, c.gens)
	})
}

// LockDrive is ChangeDrive for removing rows that nobody can reach any more. Clients
// have been told already, so the generation stays as it is.
func (d *DB) LockDrive(ctx context.Context, driveID string, fn func(ctx context.Context, tx *ent.Tx) error) error {
	return d.inDrives(ctx, func(ctx context.Context, tx *ent.Tx, _ *driveChange) error {
		q := tx.Drive.Query().Where(drive.ID(driveID))
		if d.RowLocks() {
			q = q.ForUpdate()
		}
		if _, err := q.Only(ctx); err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: drive not found", apperr.ErrNotFound)
			}
			return fmt.Errorf("failed to lock drive: %w", err)
		}
		return fn(ctx, tx)
	})
}

// inDrives runs fn in a transaction whose context allows writes to drives. It is READ
// COMMITTED, so that reads after the lock see what its previous holder committed: the
// default of MySQL and MariaDB would keep showing what was there before.
func (d *DB) inDrives(ctx context.Context, fn func(context.Context, *ent.Tx, *driveChange) error) error {
	err := d.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
		c := &driveChange{gens: map[string]int64{}}
		if err := fn(context.WithValue(ctx, driveChangeKey{}, c), tx, c); err != nil {
			return err
		}
		if c.sharing && !c.tree {
			return errors.New("access to an item changed, but its tree_generation didn't")
		}
		return nil
	})
	if errors.Is(err, ErrNothingChanged) {
		return nil
	}
	return err
}

// InNewDrive allows writes to a drive that the transaction itself has just created,
// which nobody else can know yet.
func InNewDrive(ctx context.Context) context.Context {
	return context.WithValue(ctx, driveChangeKey{}, &driveChange{})
}

// Unguarded switches the hooks off, for tests that write rows by hand.
func Unguarded(ctx context.Context) context.Context {
	return context.WithValue(ctx, driveChangeKey{}, &driveChange{unguarded: true})
}

type driveChangeKey struct{}

// driveChange is what the hooks know about the transaction they run in.
type driveChange struct {
	gens      map[string]int64
	unguarded bool
	// sharing is set once a grant was written, and tree once an item was marked as
	// moved or shared, or deleted.
	sharing, tree bool
}

// guardDrives refuses writes to items, versions and grants outside ChangeDrive, and
// changes to an item that don't mark it.
func guardDrives(client *ent.Client) {
	guard := func(check func(*driveChange, ent.Mutation) error) ent.Hook {
		return func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
				c, _ := ctx.Value(driveChangeKey{}).(*driveChange)
				if c == nil {
					return nil, fmt.Errorf("%s was written outside db.ChangeDrive", m.Type())
				}
				if !c.unguarded {
					if err := check(c, m); err != nil {
						return nil, err
					}
				}
				return next.Mutate(ctx, m)
			})
		}
	}
	client.DriveItem.Use(guard(func(c *driveChange, m ent.Mutation) error {
		return c.checkItem(m.(*ent.DriveItemMutation))
	}))
	client.FileVersion.Use(guard(func(*driveChange, ent.Mutation) error { return nil }))
	client.Grant.Use(guard(func(c *driveChange, _ ent.Mutation) error {
		c.sharing = true
		return nil
	}))
}

func (c *driveChange) checkItem(m *ent.DriveItemMutation) error {
	if m.Op().Is(ent.OpDelete | ent.OpDeleteOne) {
		c.tree = true
		return nil
	}
	if gen, ok := m.Generation(); !ok || gen <= 0 {
		return errors.New("an item was written without its new generation")
	}
	if _, ok := m.TreeGeneration(); ok {
		c.tree = true
	} else if m.Op().Is(ent.OpUpdate|ent.OpUpdateOne) && changesTree(m) {
		return errors.New("an item was moved, trashed, restored or restricted without its new tree_generation")
	}
	return nil
}

// changesTree reports whether a change affects who can reach the item, and where.
func changesTree(m *ent.DriveItemMutation) bool {
	_, parent := m.ParentID()
	_, trashed := m.TrashedAt()
	_, inherit := m.InheritPerms()
	return parent || trashed || inherit || m.ParentIDCleared() || m.TrashedAtCleared()
}
