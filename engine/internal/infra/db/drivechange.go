package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"platrium/internal/apperr"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/grant"
)

// Every change in a drive goes through ChangeDrive or ChangeDrives. They raise the
// drive's generation, which takes the drive's row lock until the transaction ends.
// So changes in one drive happen one at a time, their generations become visible in
// order, and a reader that has seen generation 7 has not missed anything up to 7.
//
// The change feed finds what changed by the generation on each item. An operation
// doesn't set it, and can't. Hooks on the client (see guardDrives) do that:
//
//   - An item that is written gets the new generation, and also as tree_generation if
//     it moved, if who can reach it changed, or if its confidentiality tag did.
//   - An item whose grants or versions were written gets it at the end of the change.
//   - An item that is deleted leaves a row in deleted_items.
//   - A write outside of these functions is an error, and so is one to another drive
//     than the one that was locked.
//
// Raw SQL would get past the hooks, so a test looks for it in the source.

// ErrNothingChanged is what fn returns when it turns out that there is nothing to do.
// The transaction is rolled back, the generation stays as it is, and the call
// succeeds.
var ErrNothingChanged = errors.New("nothing changed")

// ChangeDrive runs fn in a transaction that changes something in a drive. fn must use
// the context it is given.
func (d *DB) ChangeDrive(ctx context.Context, driveID string, fn func(ctx context.Context, tx *ent.Tx) error) error {
	return d.ChangeDrives(ctx, []string{driveID}, func(ctx context.Context, tx *ent.Tx) error {
		return fn(InDrive(ctx, driveID), tx)
	})
}

// ChangeDrives is ChangeDrive for several drives at once. Updates and deletes need a
// context from InDrive, which says which of them they are for.
func (d *DB) ChangeDrives(ctx context.Context, driveIDs []string, fn func(ctx context.Context, tx *ent.Tx) error) error {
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
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return c.markOwners(ctx, tx)
	})
}

// InDrive says which of several locked drives the writes with this context are for.
func InDrive(ctx context.Context, driveID string) context.Context {
	s, _ := ctx.Value(driveScopeKey{}).(driveScope)
	s.drive = driveID
	return context.WithValue(ctx, driveScopeKey{}, s)
}

// LockDrive is ChangeDrive for removing rows that nobody can reach any more. Clients
// have been told already, so the generation stays as it is, and items can't be
// changed.
func (d *DB) LockDrive(ctx context.Context, driveID string, fn func(ctx context.Context, tx *ent.Tx) error) error {
	return d.LockDrives(ctx, []string{driveID}, func(ctx context.Context, tx *ent.Tx) error {
		return fn(InDrive(ctx, driveID), tx)
	})
}

// LockDrives is LockDrive for several drives at once, as ChangeDrives is for ChangeDrive.
// It also serves changes elsewhere that must not run while a drive changes.
func (d *DB) LockDrives(ctx context.Context, driveIDs []string, fn func(ctx context.Context, tx *ent.Tx) error) error {
	ids := slices.Compact(slices.Sorted(slices.Values(driveIDs))) // as in ChangeDrives
	return d.inDrives(ctx, func(ctx context.Context, tx *ent.Tx, _ *driveChange) error {
		for _, id := range ids {
			q := tx.Drive.Query().Where(drive.ID(id))
			if d.RowLocks() {
				q = q.ForUpdate()
			}
			if _, err := q.Only(ctx); err != nil {
				if ent.IsNotFound(err) {
					return fmt.Errorf("%w: drive not found", apperr.ErrNotFound)
				}
				return fmt.Errorf("failed to lock drive: %w", err)
			}
		}
		return fn(ctx, tx)
	})
}

// Announce calls DriveChanged for a drive whose generation stays as it is, because only
// what it holds changed: clients show that too.
func (d *DB) Announce(ctx context.Context, driveID string) {
	if d.DriveChanged == nil {
		return
	}
	if row, err := d.Drive.Get(ctx, driveID); err == nil {
		d.DriveChanged(driveID, row.Generation)
	}
}

// inDrives runs fn in a transaction whose context allows writes to drives. It is READ
// COMMITTED, so that reads after the lock see what its previous holder committed: the
// default of MySQL and MariaDB would keep showing what was there before.
func (d *DB) inDrives(ctx context.Context, fn func(context.Context, *ent.Tx, *driveChange) error) error {
	var c *driveChange
	err := d.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
		c = newDriveChange()
		return fn(context.WithValue(ctx, driveScopeKey{}, driveScope{driveChange: c}), tx, c)
	})
	if errors.Is(err, ErrNothingChanged) {
		return nil
	}
	if err == nil && d.DriveChanged != nil {
		for id, generation := range c.gens { // none if the drive was only locked
			d.DriveChanged(id, generation)
		}
	}
	return err
}

// InNewDrive allows writes to a drive that the transaction itself has just created,
// which nobody else can know yet.
func InNewDrive(ctx context.Context, d *ent.Drive) context.Context {
	c := newDriveChange()
	c.gens[d.ID] = d.Generation
	return context.WithValue(ctx, driveScopeKey{}, driveScope{driveChange: c, drive: d.ID})
}

// Unguarded switches the hooks off, for tests that write rows by hand.
func Unguarded(ctx context.Context) context.Context {
	return context.WithValue(ctx, driveScopeKey{}, driveScope{driveChange: &driveChange{unguarded: true}})
}

type driveScopeKey struct{}

// driveScope is what the hooks know about a write.
type driveScope struct {
	*driveChange
	// drive is the one that is written to, or empty if there are several.
	drive string
	// access is set while marking items whose grants changed.
	access bool
}

// driveChange is what the hooks know about the transaction.
type driveChange struct {
	unguarded bool
	// gens has the new generation of each drive that was raised.
	gens map[string]int64
	// shared and revised have the items whose grants and versions were written.
	shared, revised map[string]bool
	// marked has items that got their generation, and current the versions that became
	// current together with that.
	marked, current map[string]bool
}

func newDriveChange() *driveChange {
	return &driveChange{
		gens: map[string]int64{}, shared: map[string]bool{}, revised: map[string]bool{},
		marked: map[string]bool{}, current: map[string]bool{},
	}
}

// markOwners marks the items whose grants or versions were written.
func (c *driveChange) markOwners(ctx context.Context, tx *ent.Tx) error {
	mark := func(ids map[string]bool, access bool) error {
		if len(ids) == 0 {
			return nil
		}
		items, err := tx.DriveItem.Query().Where(driveitem.IDIn(slices.Sorted(maps.Keys(ids))...)).All(ctx)
		if err != nil {
			return err
		}
		for _, it := range items {
			scope := driveScope{driveChange: c, drive: it.DriveID, access: access}
			err := tx.DriveItem.UpdateOneID(it.ID).
				SetUpdatedAt(it.UpdatedAt). // its content is as old as before
				Exec(context.WithValue(ctx, driveScopeKey{}, scope))
			if err != nil {
				return fmt.Errorf("failed to mark a changed item: %w", err)
			}
		}
		return nil
	}
	maps.DeleteFunc(c.revised, func(id string, _ bool) bool { return c.marked[id] || c.shared[id] })
	if err := mark(c.shared, true); err != nil {
		return err
	}
	return mark(c.revised, false)
}

// unannounced says whether clients never see what these fields say.
func unannounced(fields []string) bool {
	return !slices.ContainsFunc(fields, func(f string) bool {
		return f != fileversion.FieldManifest && f != fileversion.FieldThumbnail && f != fileversion.FieldUpdatedAt
	})
}

// guardDrives adds the hooks.
func guardDrives(client *ent.Client) {
	guard := func(before func(context.Context, driveScope, ent.Mutation) error) ent.Hook {
		return func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
				s, _ := ctx.Value(driveScopeKey{}).(driveScope)
				if m.Type() == ent.TypeFileVersion && m.Op().Is(ent.OpUpdate) && unannounced(append(m.Fields(), m.ClearedFields()...)) {
					// Whose chunks a version has is nothing to announce, and its thumbnail is announced with its file.
					return next.Mutate(ctx, m)
				}
				if s.driveChange == nil {
					return nil, fmt.Errorf("%s was written outside db.ChangeDrive", m.Type())
				}
				if !s.unguarded {
					if err := before(ctx, s, m); err != nil {
						return nil, err
					}
				}
				return next.Mutate(ctx, m)
			})
		}
	}
	client.DriveItem.Use(guard(func(ctx context.Context, s driveScope, m ent.Mutation) error {
		return s.writeItem(ctx, m.(*ent.DriveItemMutation))
	}))
	client.FileVersion.Use(guard(func(ctx context.Context, s driveScope, m ent.Mutation) error {
		return s.writeVersion(ctx, m.(*ent.FileVersionMutation))
	}))
	client.Grant.Use(guard(func(ctx context.Context, s driveScope, m ent.Mutation) error {
		return s.writeGrant(ctx, m.(*ent.GrantMutation))
	}))
	client.Drive.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			dm := m.(*ent.DriveMutation)
			_, set := dm.Generation()
			_, added := dm.AddedGeneration()
			s, _ := ctx.Value(driveScopeKey{}).(driveScope)
			// Only ChangeDrives has a scope without a drive.
			if (set || added) && !m.Op().Is(ent.OpCreate) && (s.driveChange == nil || !s.unguarded && s.drive != "") {
				return nil, errors.New("only db.ChangeDrive raises the generation of a drive")
			}
			return next.Mutate(ctx, m)
		})
	})
}

var errWhichDrive = errors.New("several drives are locked, say which one is written to with db.InDrive")

func (s driveScope) writeItem(ctx context.Context, m *ent.DriveItemMutation) error {
	if m.Op().Is(ent.OpDelete | ent.OpDeleteOne) {
		if s.drive == "" {
			return errWhichDrive
		}
		m.Where(driveitem.DriveID(s.drive))
		return s.recordDeleted(ctx, m)
	}
	generation, _ := m.Generation()
	tree, _ := m.TreeGeneration()
	_, added := m.AddedGeneration()
	_, addedTree := m.AddedTreeGeneration()
	if generation != 0 || tree != 0 || added || addedTree {
		return errors.New("db.ChangeDrive sets the generations of an item, not the caller")
	}

	driveID := s.drive
	if m.Op().Is(ent.OpCreate) {
		driveID, _ = m.DriveID()
	} else if driveID == "" {
		return errWhichDrive
	} else {
		m.Where(driveitem.DriveID(driveID)) // so nothing is written in a drive that isn't locked
	}
	gen := s.gens[driveID]
	if gen == 0 {
		return errors.New("an item was written in a drive whose generation wasn't raised")
	}
	m.SetGeneration(gen)
	if !m.Op().Is(ent.OpCreate) && (s.access || changesTree(m)) {
		m.SetTreeGeneration(gen)
	}

	if id, ok := m.ID(); ok {
		s.marked[id] = true
	}
	if version, ok := m.CurrentVersionID(); ok {
		s.current[version] = true
	}
	return nil
}

// changesTree reports whether an update affects everything in the item too: who can reach
// it, where, and how confidential it is.
func changesTree(m *ent.DriveItemMutation) bool {
	_, parent := m.ParentID()
	_, trashed := m.TrashedAt()
	_, inherit := m.InheritPerms()
	_, tag := m.TagID()
	return parent || trashed || inherit || tag || m.TagIDCleared() || m.ParentIDCleared() || m.TrashedAtCleared()
}

func (s driveScope) writeVersion(ctx context.Context, m *ent.FileVersionMutation) error {
	if s.gens[s.drive] == 0 && s.drive != "" {
		if m.Op().Is(ent.OpDelete | ent.OpDeleteOne) {
			return nil // a purge
		}
		return errors.New("a version was written in a drive whose generation wasn't raised")
	}
	if m.Op().Is(ent.OpCreate) {
		id, _ := m.ID()
		file, _ := m.FileID()
		if !s.current[id] { // else the file was marked when this became its current one
			s.revised[file] = true
		}
		return nil
	}
	ids, err := m.IDs(ctx)
	if err != nil {
		return err
	}
	files, err := m.Client().FileVersion.Query().Where(fileversion.IDIn(ids...)).Select(fileversion.FieldFileID).Strings(ctx)
	for _, id := range files {
		s.revised[id] = true
	}
	return err
}

func (s driveScope) writeGrant(ctx context.Context, m *ent.GrantMutation) error {
	if m.Op().Is(ent.OpCreate) {
		if id, _ := m.DriveID(); s.gens[id] == 0 {
			return errors.New("a grant was written in a drive whose generation wasn't raised")
		}
		item, _ := m.ResourceID()
		s.shared[item] = true
		return nil
	}
	if s.drive == "" {
		return errWhichDrive
	}
	m.Where(grant.DriveID(s.drive))
	if s.gens[s.drive] == 0 {
		if m.Op().Is(ent.OpDelete | ent.OpDeleteOne) {
			return nil // a purge
		}
		return errors.New("a grant was written in a drive whose generation wasn't raised")
	}
	ids, err := m.IDs(ctx)
	if err != nil {
		return err
	}
	items, err := m.Client().Grant.Query().Where(grant.IDIn(ids...)).Select(grant.FieldResourceID).Strings(ctx)
	for _, id := range items {
		s.shared[id] = true
	}
	return err
}

// recordDeleted keeps the IDs of items that go for good, for clients that still know
// them.
func (s driveScope) recordDeleted(ctx context.Context, m *ent.DriveItemMutation) error {
	ids, err := m.IDs(ctx)
	if err != nil {
		return err
	}
	client := m.Client()
	items, err := client.DriveItem.Query().Where(driveitem.IDIn(ids...)).All(ctx)
	if err != nil || len(items) == 0 {
		return err
	}
	d, err := client.Drive.Get(ctx, s.drive)
	if err != nil {
		return err
	}
	var records []*ent.DeletedItemCreate
	for _, it := range items {
		gen := s.gens[s.drive]
		if gen == 0 {
			// A purge. What lies in a folder from the trash disappeared with it, so it
			// needs no row of its own. The exception is what moved there lately: a client
			// may still know it somewhere else.
			if it.TrashedAt == nil && it.TreeGeneration <= d.FeedFloor {
				continue
			}
			gen = it.Generation
		}
		if it.ParentID != nil { // without its root, the drive goes too
			records = append(records, client.DeletedItem.Create().SetID(it.ID).SetDriveID(it.DriveID).SetGeneration(gen))
		}
	}
	if len(records) == 0 {
		return nil
	}
	if err := client.DeletedItem.CreateBulk(records...).Exec(ctx); err != nil {
		return fmt.Errorf("failed to record deleted items: %w", err)
	}
	return nil
}
