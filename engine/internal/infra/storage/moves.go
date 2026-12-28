package storage

import (
	"cmp"
	"context"
	"time"

	"platrium/internal/audit"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/schema"
)

// Files move out of a backend, or those of a tenant to its pool. Both work in the same way,
// and this is where they differ.

// moves is one row of the database that has a move: a backend, or a tenant.
type moves interface {
	get(ctx context.Context) (*moveRow, error)
	// claim puts a run in charge, and keep says that it is still there. Both return 0 if
	// another one is.
	claim(ctx context.Context, version int, run string, until time.Time) (int, error)
	keep(ctx context.Context, run string, until time.Time) (int, error)
	// update is like Backends.update. What change does to the move and the run is saved.
	update(ctx context.Context, change func(*moveRow) error, events ...*audit.Event) error
	// some moves the next chunks. What it did is in did, also after an error.
	some(ctx context.Context, m schema.StorageMove, did *moved) error
	// late says whether something arrived after the move was done.
	late(ctx context.Context, r *moveRow) (bool, error)
}

func (b *Backends) moves(of MoveArgs) moves {
	if of.Tenant != "" {
		return tenantMoves{b, of.Tenant}
	}
	return backendMoves{b, of.Backend}
}

// String is for the log.
func (a MoveArgs) String() string {
	if a.Tenant != "" {
		return "tenant " + a.Tenant
	}
	return "backend " + a.Backend
}

// moveRow is what such a row says about its move.
type moveRow struct {
	of           MoveArgs
	version      int
	updatedAt    time.Time
	move         *schema.StorageMove
	runID        *string
	runningUntil *time.Time
	// uploadsUntil is until when something may arrive in the storage that the files leave.
	uploadsUntil *time.Time
	// ready says whether the files can move at all.
	ready bool
	item  audit.Party
}

// runs says whether there is something for a worker to do, now or at move.Next.
func (r *moveRow) runs() bool {
	return r.ready && active(r.move) && MoveState(r.move.State) != MovePaused
}

func (r *moveRow) sameMove(m schema.StorageMove) bool {
	return r.move != nil && r.move.StartedAt.Equal(m.StartedAt)
}

func (r *moveRow) event(action audit.Action) audit.Event {
	to := r.move.To
	if r.of.Tenant != "" {
		to = cmp.Or(to, DefaultPool)
	}
	return audit.Event{Action: action, TenantID: audit.Native, Item: r.item, Details: audit.Details{"to": to}}
}

type backendMoves struct {
	*Backends
	id string
}

func rowOf(r *ent.StorageBackend) *moveRow {
	return &moveRow{
		of: MoveArgs{Backend: r.ID}, version: r.Version, updatedAt: r.UpdatedAt, move: r.Move,
		runID: r.RunID, runningUntil: r.RunningUntil, uploadsUntil: r.UploadsUntil,
		ready: ready(r), item: event("", r).Item,
	}
}

func (b backendMoves) get(ctx context.Context) (*moveRow, error) {
	r, err := b.db.StorageBackend.Get(ctx, b.id)
	if err != nil {
		return nil, err
	}
	return rowOf(r), nil
}

func (b backendMoves) claim(ctx context.Context, version int, run string, until time.Time) (int, error) {
	return b.db.StorageBackend.Update().Where(storagebackend.ID(b.id), storagebackend.Version(version)).
		SetRunID(run).SetRunningUntil(until).AddVersion(1).Save(ctx)
}

func (b backendMoves) keep(ctx context.Context, run string, until time.Time) (int, error) {
	return b.db.StorageBackend.Update().Where(storagebackend.ID(b.id), storagebackend.RunID(run)).SetRunningUntil(until).Save(ctx)
}

func (b backendMoves) update(ctx context.Context, change func(*moveRow) error, events ...*audit.Event) error {
	return b.Backends.update(ctx, b.id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		now := rowOf(r)
		if err := change(now); err != nil {
			return err
		}
		if now.move == nil {
			u.ClearMove()
		} else {
			u.SetMove(now.move)
		}
		if now.runID == nil {
			release(u)
		}
		return nil
	}, events...)
}

func (b backendMoves) some(ctx context.Context, m schema.StorageMove, did *moved) error {
	return b.moveSome(ctx, b.id, "", m.To, m, did)
}

func (b backendMoves) late(ctx context.Context, r *moveRow) (bool, error) {
	row, err := b.db.StorageBackend.Get(ctx, b.id)
	if err != nil || !ready(row) || row.Enabled {
		return false, err
	}
	if left, err := b.stillIn(ctx, b.id, "", r.move.Unreadable); err != nil || !left {
		return false, err
	}
	to, err := b.db.StorageBackend.Get(ctx, r.move.To)
	if ent.IsNotFound(err) || err == nil && !b.takesFiles(to) {
		return false, nil // an administrator has to choose another one
	}
	return err == nil, err
}
