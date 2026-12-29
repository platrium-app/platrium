package orchestrator

import (
	"context"
	"database/sql"
	"fmt"

	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/auth/actor"
	"platrium/internal/authz"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"

	nanoid "github.com/matoous/go-nanoid/v2"
)

// maxMembersAtOnce is how many members one request may add or remove.
const maxMembersAtOnce = 200

// GroupAdmin is how an organization's administrators manage its groups. Like UserAdmin,
// every method re-checks the permission it needs. Only groups of the built-in provider can
// be changed: any other mirrors a group of its provider, which would overwrite it.
type GroupAdmin struct {
	db     *db.DB
	groups *identity.GroupStore
	users  *identity.UserStore
	idps   *auth.IdpStore
	authz  authz.Membership
}

func NewGroupAdmin(d *db.DB, gs *identity.GroupStore, us *identity.UserStore, is *auth.IdpStore, az authz.Membership) *GroupAdmin {
	return &GroupAdmin{db: d, groups: gs, users: us, idps: is, authz: az}
}

// ManagedGroup is a group as one particular administrator sees it.
type ManagedGroup struct {
	*identity.GroupListItem
	Editable bool
}

func groupView(ac *actor.Identity, g *identity.GroupListItem) *ManagedGroup {
	return &ManagedGroup{GroupListItem: g, Editable: ac.Perms.Has(authz.PermGroupsManage) && auth.IdpType(g.IdpType).IsLocal()}
}

// List returns a page of the organization's groups and the total matching.
func (a *GroupAdmin) List(ctx context.Context, p authz.Principal, f identity.GroupFilter, after *identity.GroupCursor, limit int) (items []*ManagedGroup, hasNext bool, total int, err error) {
	ac, err := requirePermission(ctx, p, authz.PermUsersRead, a.users.Access)
	if err != nil {
		return nil, false, 0, err
	}
	rows, err := a.groups.List(ctx, ac.TenantID, f, after, limit+1) // one extra says whether there is more
	if err != nil {
		return nil, false, 0, err
	}
	if hasNext = len(rows) > limit; hasNext {
		rows = rows[:limit]
	}
	if total, err = a.groups.Count(ctx, ac.TenantID, f); err != nil {
		return nil, false, 0, err
	}
	items = make([]*ManagedGroup, 0, len(rows))
	for _, g := range rows {
		items = append(items, groupView(ac, g))
	}
	return items, hasNext, total, nil
}

// Create makes a group with nobody in it.
func (a *GroupAdmin) Create(ctx context.Context, p authz.Principal, name string) (*ManagedGroup, error) {
	ac, err := requirePermission(ctx, p, authz.PermGroupsManage, a.users.Access)
	if err != nil {
		return nil, err
	}
	idp, err := a.idps.LocalForTenant(ctx, ac.TenantID)
	if err != nil {
		return nil, err
	}
	externalID, err := nanoid.New()
	if err != nil {
		return nil, err
	}
	var id string
	err = a.named(ctx, ac, name, "", func(tx *ent.Tx, name string) error {
		g, err := a.groups.CreateGroupTx(ctx, tx, ac.TenantID, idp.ID, externalID, name)
		if err != nil {
			return err
		}
		id = g.ID
		audit.InTx(ctx, tx, audit.Event{Action: audit.GroupCreated, Item: audit.Group(g.ID, g.Name)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return a.get(ctx, ac, id)
}

// Rename changes the name of a group.
func (a *GroupAdmin) Rename(ctx context.Context, p authz.Principal, id, name string) (*ManagedGroup, error) {
	ac, g, err := a.editable(ctx, p, id)
	if err != nil {
		return nil, err
	}
	err = a.named(ctx, ac, name, id, func(tx *ent.Tx, name string) error {
		if name == g.Name {
			return nil
		}
		e := audit.Event{Action: audit.GroupRenamed, Item: audit.Group(id, name), Details: audit.Details{}}
		e.Details.Change("name", g.Name, name)
		audit.InTx(ctx, tx, e)
		return a.groups.RenameTx(ctx, tx, ac.TenantID, id, name)
	})
	if err != nil {
		return nil, err
	}
	return a.get(ctx, ac, id)
}

// Delete removes a group, and with it what was only shared with the group.
func (a *GroupAdmin) Delete(ctx context.Context, p authz.Principal, id string) error {
	ac, _, err := a.editable(ctx, p, id)
	if err != nil {
		return err
	}
	return a.authz.DeleteGroup(ctx, ac.TenantID, id)
}

// AddMembers puts people and other groups in a group.
func (a *GroupAdmin) AddMembers(ctx context.Context, p authz.Principal, id string, userIDs, groupIDs []string) (*ManagedGroup, error) {
	return a.changeMembers(ctx, p, id, userIDs, groupIDs, a.authz.AddMember)
}

// RemoveMembers takes people and other groups out of a group.
func (a *GroupAdmin) RemoveMembers(ctx context.Context, p authz.Principal, id string, userIDs, groupIDs []string) (*ManagedGroup, error) {
	return a.changeMembers(ctx, p, id, userIDs, groupIDs, a.authz.RemoveMember)
}

func (a *GroupAdmin) changeMembers(ctx context.Context, p authz.Principal, id string, userIDs, groupIDs []string,
	change func(ctx context.Context, tenantID, groupID string, mt authz.MemberType, memberIDs ...string) error) (*ManagedGroup, error) {
	ac, _, err := a.editable(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if n := len(userIDs) + len(groupIDs); n == 0 || n > maxMembersAtOnce {
		return nil, invalid("name between 1 and %d members", maxMembersAtOnce)
	}
	if len(groupIDs) > 0 { // first, because only these can be refused for being the wrong ones
		if err := change(ctx, ac.TenantID, id, authz.MemberGroup, groupIDs...); err != nil {
			return nil, err
		}
	}
	if len(userIDs) > 0 {
		if err := change(ctx, ac.TenantID, id, authz.MemberUser, userIDs...); err != nil {
			return nil, err
		}
	}
	return a.get(ctx, ac, id)
}

func (a *GroupAdmin) get(ctx context.Context, ac *actor.Identity, id string) (*ManagedGroup, error) {
	g, err := a.groups.GetItem(ctx, ac.TenantID, id)
	if err != nil {
		return nil, err
	}
	return groupView(ac, g), nil
}

// editable loads a group that the administrator wants to change.
func (a *GroupAdmin) editable(ctx context.Context, p authz.Principal, id string) (*actor.Identity, *ManagedGroup, error) {
	ac, err := requirePermission(ctx, p, authz.PermGroupsManage, a.users.Access)
	if err != nil {
		return nil, nil, err
	}
	g, err := a.get(ctx, ac, id)
	if err != nil {
		return nil, nil, err
	}
	if !g.Editable {
		return nil, nil, invalid("this group is managed by %s and cannot be edited here", g.IdpName)
	}
	return ac, g, nil
}

// named runs a change that gives a group a name. Two groups with the same one could not be
// told apart when something is shared, so the tenant is locked while it looks for another.
func (a *GroupAdmin) named(ctx context.Context, ac *actor.Identity, name, exceptID string, fn func(tx *ent.Tx, name string) error) error {
	name, err := normalizeName(name)
	if err != nil {
		return err
	}
	return a.db.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
		if err := a.users.LockTenantTx(ctx, tx, ac.TenantID); err != nil {
			return err
		}
		if taken, err := a.groups.NameTakenTx(ctx, tx, ac.TenantID, name, exceptID); err != nil {
			return err
		} else if taken {
			return fmt.Errorf("%w: there is already a group called “%s”", identity.ErrConflict, name)
		}
		return fn(tx, name)
	})
}
