package sqlauthz

import (
	"context"
	"fmt"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/grant"
)

// Every write to an item's grants goes through the same steps, so that
// the rules in authz.CheckChange cannot be skipped by a writer that forgets
// them:
//
//  1. change opens a transaction that raises the generation of the item's drive,
//     which also serializes writers on that drive,
//  2. checkChange loads the grants as they are, builds them as they would be,
//     and runs authz.CheckChange,
//  3. the writer writes,
//  4. change marks the item, so that the change feed tells who gained or lost it.
//
// The rules themselves live in package authz and know nothing of SQL.

// change runs a change of who can reach an item. fn gets the item and its drive as
// they are under the drive's lock, so two admins removing each other at once cannot
// both pass the rules.
func (a *Authorizer) change(ctx context.Context, tenantID, itemID string, fn func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, d *ent.Drive, gen int64) error) error {
	load := func(items *ent.DriveItemClient) (*ent.DriveItem, error) {
		item, err := items.Query().Where(driveitem.ID(itemID), driveitem.TenantID(tenantID)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: item", authz.ErrNotFound)
		}
		return item, err
	}
	item, err := load(a.db.DriveItem) // only for its drive, which never changes
	if err != nil {
		return err
	}
	return a.db.ChangeDrive(ctx, item.DriveID, func(ctx context.Context, tx *ent.Tx, gen int64) error {
		item, err := load(tx.DriveItem)
		if err != nil {
			return err
		}
		d, err := tx.Drive.Get(ctx, item.DriveID)
		if err != nil {
			return err
		}
		if err := fn(ctx, tx, item, d, gen); err != nil {
			return err
		}
		return tx.DriveItem.UpdateOneID(item.ID).
			SetGeneration(gen).
			SetTreeGeneration(gen).
			SetUpdatedAt(item.UpdatedAt). // its content is as old as before
			Exec(ctx)
	})
}

// pending is a change a writer is about to make.
type pending struct {
	op        authz.ChangeOp
	actor     authz.Principal
	actorCaps authz.Capability
	item      *ent.DriveItem
	drive     *ent.Drive
	// after builds the item's grants as they will be, from how they are now.
	after func(before []authz.Grant) []authz.Grant
}

// checkChange loads the item's grants and runs the rules over the change. Call
// it with the drive locked.
func (a *Authorizer) checkChange(ctx context.Context, tx *ent.Tx, p pending) error {
	rows, err := tx.Grant.Query().Where(grant.ResourceID(p.item.ID)).All(ctx)
	if err != nil {
		return err
	}
	before := make([]authz.Grant, 0, len(rows))
	for _, g := range rows {
		before = append(before, *grantFromEnt(g))
	}

	roles, err := roleContext(ctx, tx, p.item)
	if err != nil {
		return err
	}
	t, err := tx.Tenant.Get(ctx, p.item.TenantID)
	if err != nil {
		return err
	}

	return authz.CheckChange(authz.Change{
		Op:        p.op,
		Actor:     p.actor,
		ActorCaps: p.actorCaps,
		Item: authz.ItemFacts{
			ID:          p.item.ID,
			IsDriveRoot: p.item.ParentID == nil,
			SharedDrive: p.drive.Type == drive.TypeSHARED,
			Roles:       roles,
		},
		PublicSharingAllowed: t.AllowPublicSharing,
		Before:               before,
		After:                p.after(before),
	})
}

// withGrant returns grants with g replacing any grant to the same subject.
func withGrant(grants []authz.Grant, g authz.Grant) []authz.Grant {
	out := withoutSubject(grants, g.Subject)
	return append(out, g)
}

// withoutSubject returns grants without the one to s.
func withoutSubject(grants []authz.Grant, s authz.Subject) []authz.Grant {
	out := make([]authz.Grant, 0, len(grants)+1)
	for _, g := range grants {
		if g.Subject != s {
			out = append(out, g)
		}
	}
	return out
}
