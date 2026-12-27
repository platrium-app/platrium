package sqlauthz

import (
	"context"
	"fmt"
	"time"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/group"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/user"
)

// require loads the actor's capabilities on an item and checks they include
// need. An item the actor cannot see at all is ErrNotFound, so existence never
// leaks; an item they can see but may not touch is ErrForbidden.
func (a *Authorizer) require(ctx context.Context, actor authz.Principal, itemID string, need authz.Capability) (authz.Capability, error) {
	if actor.IsAnonymous() {
		return 0, fmt.Errorf("%w: sign in required", authz.ErrForbidden)
	}
	caps, err := a.Caps(ctx, actor, itemID)
	if err != nil {
		return 0, err
	}
	if caps == 0 {
		err = fmt.Errorf("%w: item", authz.ErrNotFound)
	} else if !caps.Has(need) {
		err = fmt.Errorf("%w: requires %s", authz.ErrForbidden, need)
	}
	if err != nil {
		audit.RefuseItem(ctx, a.db.Client, itemID, err)
		return 0, err
	}
	return caps, nil
}

func grantFromEnt(g *ent.Grant) *authz.Grant {
	out := &authz.Grant{
		ID:        g.ID,
		TenantID:  g.TenantID,
		DriveID:   g.DriveID,
		ItemID:    g.ResourceID,
		Subject:   authz.Subject{Type: authz.SubjectType(g.SubjectType), ID: g.SubjectID},
		Role:      authz.Role(g.Role),
		Caps:      authz.Capability(g.Caps),
		ExpiresAt: g.ExpiresAt,
		CreatedAt: g.CreatedAt,
	}
	if g.CreatedBy != nil {
		out.CreatedBy = *g.CreatedBy
	}
	return out
}

// Grant shares an item with a subject. Sharing again with the same subject
// replaces the earlier grant.
func (a *Authorizer) Grant(ctx context.Context, actor authz.Principal, in authz.GrantInput) (*authz.Grant, error) {
	caps, err := authz.GrantCaps(in.Role, in.NoDownload)
	if err != nil {
		return nil, fmt.Errorf("%w: role %q cannot be granted", authz.ErrInvalid, in.Role)
	}
	caps = authz.Normalize(caps)
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) {
		return nil, fmt.Errorf("%w: expiry must be in the future", authz.ErrInvalid)
	}

	actorCaps, err := a.require(ctx, actor, in.ItemID, authz.CapShare)
	if err != nil {
		return nil, err
	}

	var result *ent.Grant
	err = a.change(ctx, actor.TenantID, in.ItemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, d *ent.Drive) error {
		if err := a.validateSubject(ctx, tx, actor.TenantID, in.Subject); err != nil {
			return err
		}
		err := a.checkChange(ctx, tx, pending{
			op: authz.OpGrant, actor: actor, actorCaps: actorCaps, item: item, drive: d,
			after: func(before []authz.Grant) []authz.Grant {
				return withGrant(before, authz.Grant{Subject: in.Subject, Role: in.Role, Caps: caps, ExpiresAt: in.ExpiresAt})
			},
		})
		if err != nil {
			return err
		}
		before, err := granted(ctx, tx, toSubject(item.ID, in.Subject))
		if err != nil {
			return err
		}
		if err := recordShare(ctx, tx, item, before, &authz.Grant{Subject: in.Subject, Role: in.Role, Caps: caps, ExpiresAt: in.ExpiresAt}); err != nil {
			return err
		}
		result, err = upsertGrant(ctx, tx, item, in.Subject, in.Role, caps, in.ExpiresAt, actor.UserID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return grantFromEnt(result), nil
}

// roleContext says which roles an item can be shared with: a shared drive's
// root takes members at every level, and anything else is shared as a Viewer
// or an Editor.
func roleContext(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) (authz.RoleContext, error) {
	if item.ParentID == nil {
		d, err := tx.Drive.Get(ctx, item.DriveID)
		if err != nil {
			return 0, err
		}
		if d.Type == drive.TypeSHARED {
			return authz.ContextDriveMember, nil
		}
	}
	return authz.ContextItemShare, nil
}

// validateSubject checks the subject is well formed and exists in the actor's
// tenant. Grants never cross tenants. Whether the actor may grant to it is for
// the rules in authz.
func (a *Authorizer) validateSubject(ctx context.Context, tx *ent.Tx, tenantID string, s authz.Subject) error {
	switch s.Type {
	case authz.SubjectUser:
		ok, err := tx.User.Query().Where(user.ID(s.ID), user.TenantID(tenantID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: user", authz.ErrNotFound)
		}
	case authz.SubjectGroup:
		ok, err := tx.Group.Query().Where(group.ID(s.ID), group.TenantID(tenantID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: group", authz.ErrNotFound)
		}
	case authz.SubjectTenant:
		if s.ID != tenantID {
			return fmt.Errorf("%w: a tenant grant must name the actor's tenant", authz.ErrInvalid)
		}
	case authz.SubjectPublic:
		if s.ID != authz.PublicSubjectID {
			return fmt.Errorf("%w: a public grant uses subject %q", authz.ErrInvalid, authz.PublicSubjectID)
		}
	default:
		return fmt.Errorf("%w: unknown subject type %q", authz.ErrInvalid, s.Type)
	}
	return nil
}

// toSubject matches the grant of an item to a subject.
func toSubject(itemID string, s authz.Subject) predicate.Grant {
	return grant.And(grant.ResourceID(itemID), grant.SubjectType(string(s.Type)), grant.SubjectID(s.ID))
}

// upsertGrant writes the single grant for (item, subject), replacing any
// existing one.
func upsertGrant(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, s authz.Subject, role authz.Role, caps authz.Capability, expires *time.Time, createdBy string) (*ent.Grant, error) {
	existing, err := tx.Grant.Query().
		Where(toSubject(item.ID, s)).
		Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}

	if existing != nil {
		upd := tx.Grant.UpdateOne(existing).SetRole(string(role)).SetCaps(int64(caps))
		if expires != nil {
			upd.SetExpiresAt(expires.UTC())
		} else {
			upd.ClearExpiresAt()
		}
		return upd.Save(ctx)
	}

	create := tx.Grant.Create().
		SetTenantID(item.TenantID).
		SetDriveID(item.DriveID).
		SetResourceID(item.ID).
		SetSubjectType(string(s.Type)).
		SetSubjectID(s.ID).
		SetRole(string(role)).
		SetCaps(int64(caps))
	if expires != nil {
		create.SetExpiresAt(expires.UTC())
	}
	if createdBy != "" {
		create.SetCreatedBy(createdBy)
	}
	g, err := create.Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: grant already exists: %v", authz.ErrConflict, err)
		}
		return nil, err
	}
	return g, nil
}

// Revoke removes a grant. The actor needs CapShare on the grant's item.
func (a *Authorizer) Revoke(ctx context.Context, actor authz.Principal, grantID string) error {
	if actor.IsAnonymous() {
		return fmt.Errorf("%w: sign in required", authz.ErrForbidden)
	}
	g, err := a.db.Grant.Query().Where(grant.ID(grantID), grant.TenantID(actor.TenantID)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: grant", authz.ErrNotFound)
		}
		return err
	}
	actorCaps, err := a.require(ctx, actor, g.ResourceID, authz.CapShare)
	if err != nil {
		return err
	}
	return a.change(ctx, actor.TenantID, g.ResourceID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, d *ent.Drive) error {
		gone := authz.Subject{Type: authz.SubjectType(g.SubjectType), ID: g.SubjectID}
		err := a.checkChange(ctx, tx, pending{
			op: authz.OpRevoke, actor: actor, actorCaps: actorCaps, item: item, drive: d,
			after: func(before []authz.Grant) []authz.Grant { return withoutSubject(before, gone) },
		})
		if err != nil {
			return err
		}
		if err := recordShare(ctx, tx, item, grantFromEnt(g), nil); err != nil {
			return err
		}
		err = tx.Grant.DeleteOneID(g.ID).Exec(ctx)
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: grant", authz.ErrNotFound) // somebody else was faster
		}
		return err
	})
}

// ListGrants returns the grants on an item, oldest first. Requires CapShare.
func (a *Authorizer) ListGrants(ctx context.Context, actor authz.Principal, itemID string) ([]authz.Grant, error) {
	if _, err := a.require(ctx, actor, itemID, authz.CapShare); err != nil {
		return nil, err
	}
	rows, err := a.db.Grant.Query().
		Where(grant.ResourceID(itemID), grant.TenantID(actor.TenantID)).
		Order(grant.ByCreatedAt(), grant.ByID()).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list grants: %w", err)
	}
	out := make([]authz.Grant, 0, len(rows))
	for _, g := range rows {
		out = append(out, *grantFromEnt(g))
	}
	return out, nil
}

// ItemAccess returns an item's grants and whether it inherits. Requires CapShare.
func (a *Authorizer) ItemAccess(ctx context.Context, actor authz.Principal, itemID string) (*authz.ItemAccess, error) {
	grants, err := a.ListGrants(ctx, actor, itemID)
	if err != nil {
		return nil, err
	}
	item, err := a.db.DriveItem.Query().
		Where(driveitem.ID(itemID), driveitem.TenantID(actor.TenantID)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: item", authz.ErrNotFound)
		}
		return nil, err
	}
	d, err := a.db.Drive.Get(ctx, item.DriveID)
	if err != nil {
		return nil, fmt.Errorf("failed to load drive: %w", err)
	}
	inherited, err := a.inheritedGrants(ctx, actor, itemID)
	if err != nil {
		return nil, err
	}
	access := &authz.ItemAccess{ItemID: itemID, InheritsPermissions: item.InheritPerms, Grants: grants, Inherited: inherited}
	if d.OwnerID != nil {
		access.OwnerUserID = *d.OwnerID
	}
	return access, nil
}

// GrantInitial gives a user a role on an item without an acting user. See
// authz.Authorizer.GrantInitial.
func (a *Authorizer) GrantInitial(ctx context.Context, tenantID, itemID, userID string, role authz.Role) error {
	caps, err := authz.GrantCaps(role, false)
	if err != nil {
		return fmt.Errorf("%w: role %q cannot be granted", authz.ErrInvalid, role)
	}
	caps = authz.Normalize(caps)

	return a.change(ctx, tenantID, itemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, d *ent.Drive) error {
		subject := authz.Subject{Type: authz.SubjectUser, ID: userID}
		if err := a.validateSubject(ctx, tx, tenantID, subject); err != nil {
			return err
		}
		err := a.checkChange(ctx, tx, pending{
			op: authz.OpInitial, item: item, drive: d,
			after: func(before []authz.Grant) []authz.Grant {
				return withGrant(before, authz.Grant{Subject: subject, Role: role, Caps: caps})
			},
		})
		if err != nil {
			return err
		}
		_, err = upsertGrant(ctx, tx, item, subject, role, caps, nil, userID)
		return err
	})
}

// SetInheritance stops or resumes an item inheriting its ancestors' grants.
func (a *Authorizer) SetInheritance(ctx context.Context, actor authz.Principal, itemID string, inherit bool) error {
	actorCaps, err := a.require(ctx, actor, itemID, authz.CapManage)
	if err != nil {
		return err
	}

	return a.change(ctx, actor.TenantID, itemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, d *ent.Drive) error {
		if item.ParentID == nil {
			return fmt.Errorf("%w: a drive root has nothing to inherit", authz.ErrInvalid)
		}
		if item.InheritPerms == inherit {
			return db.ErrNothingChanged
		}

		// No grant is added to keep the actor in: the drive's managers keep access
		// through a restriction, and a private drive's owner always has it.
		err := a.checkChange(ctx, tx, pending{
			op: authz.OpInheritance, actor: actor, actorCaps: actorCaps, item: item, drive: d,
			after: func(before []authz.Grant) []authz.Grant { return before },
		})
		if err != nil {
			return err
		}
		if err := audit.Change(ctx, tx, audit.InheritanceChanged, "inherits", item.InheritPerms, inherit, item); err != nil {
			return err
		}
		return tx.DriveItem.UpdateOne(item).SetInheritPerms(inherit).Exec(ctx)
	})
}
