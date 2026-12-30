package sqlauthz

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/group"
	"platrium/internal/infra/db/ent/groupclosure"
	"platrium/internal/infra/db/ent/groupmember"
	"platrium/internal/infra/db/ent/policygroup"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/tenant"
	"platrium/internal/infra/db/ent/user"
)

const closureBatch = 500

// AddMember adds users or groups to a group. It is idempotent. Adding a group
// that would create a cycle (a group inside itself or one of its own members)
// is rejected.
func (a *Authorizer) AddMember(ctx context.Context, tenantID, groupID string, mt authz.MemberType, memberIDs ...string) error {
	return a.mutateMembership(ctx, tenantID, nil, func(ctx context.Context, tx *ent.Tx) ([]string, error) {
		g, err := groupOf(ctx, tx, tenantID, groupID)
		if err != nil {
			return nil, err
		}
		names, err := memberNames(ctx, tx, tenantID, mt, memberIDs)
		if err != nil {
			return nil, err
		}
		ancestors, err := ancestorGroups(ctx, tx.Client(), tenantID, groupID)
		if err != nil {
			return nil, err
		}
		have, err := tx.GroupMember.Query().
			Where(groupmember.GroupID(groupID), groupmember.MemberType(string(mt)), groupmember.MemberIDIn(memberIDs...)).
			Select(groupmember.FieldMemberID).Strings(ctx)
		if err != nil {
			return nil, err
		}

		var rows []*ent.GroupMemberCreate
		var events []audit.Event
		for _, id := range slices.Compact(slices.Sorted(slices.Values(memberIDs))) {
			if mt == authz.MemberGroup && (id == groupID || slices.Contains(ancestors, id)) {
				return nil, fmt.Errorf("%w: “%s” can't be in “%s”, because that would put a group inside itself", authz.ErrInvalid, names[id], g.Name)
			}
			if !slices.Contains(have, id) {
				rows = append(rows, tx.GroupMember.Create().SetTenantID(tenantID).SetGroupID(groupID).SetMemberType(string(mt)).SetMemberID(id))
				events = append(events, memberEvent(audit.GroupMemberAdded, g, mt, id, names[id]))
			}
		}
		if len(rows) == 0 {
			return nil, nil
		}
		for chunk := range slices.Chunk(rows, closureBatch) {
			if err := tx.GroupMember.CreateBulk(chunk...).Exec(ctx); err != nil {
				return nil, fmt.Errorf("failed to add members: %w", err)
			}
		}
		audit.InTx(ctx, tx, events...)
		return append(ancestors, groupID), nil
	})
}

// RemoveMember removes direct memberships. Removing one that does not exist
// is a no-op. Users who still belong through another path keep their access.
func (a *Authorizer) RemoveMember(ctx context.Context, tenantID, groupID string, mt authz.MemberType, memberIDs ...string) error {
	drives, err := managedThrough(ctx, a.db.Client, tenantID, groupID)
	if err != nil {
		return err
	}
	return a.mutateMembership(ctx, tenantID, drives, func(ctx context.Context, tx *ent.Tx) ([]string, error) {
		g, err := groupOf(ctx, tx, tenantID, groupID)
		if err != nil {
			return nil, err
		}
		if err := noOtherDrive(ctx, tx, tenantID, groupID, drives); err != nil {
			return nil, err
		}
		members := groupmember.And(groupmember.GroupID(groupID), groupmember.MemberType(string(mt)), groupmember.MemberIDIn(memberIDs...))
		gone, err := tx.GroupMember.Query().Where(members).Select(groupmember.FieldMemberID).Strings(ctx)
		if err != nil || len(gone) == 0 {
			return nil, err
		}
		names, err := memberNames(ctx, tx, tenantID, mt, gone)
		if err != nil {
			return nil, err
		}
		if _, err := tx.GroupMember.Delete().Where(members).Exec(ctx); err != nil {
			return nil, fmt.Errorf("failed to remove members: %w", err)
		}
		for _, id := range gone {
			audit.InTx(ctx, tx, memberEvent(audit.GroupMemberRemoved, g, mt, id, names[id]))
		}
		ancestors, err := ancestorGroups(ctx, tx.Client(), tenantID, groupID)
		return append(ancestors, groupID), err
	})
}

// DeleteGroup removes a group, its memberships and what was shared with it.
func (a *Authorizer) DeleteGroup(ctx context.Context, tenantID, groupID string) error {
	managed, err := managedThrough(ctx, a.db.Client, tenantID, groupID)
	if err != nil {
		return err
	}
	toGroup := grant.And(grant.TenantID(tenantID), grant.SubjectType(string(authz.SubjectGroup)), grant.SubjectID(groupID))
	shared, err := a.db.Grant.Query().Where(toGroup).Unique(true).Select(grant.FieldDriveID).Strings(ctx)
	if err != nil {
		return err
	}
	drives := slices.Concat(managed, shared)
	return a.db.ChangeDrives(ctx, drives, func(ctx context.Context, tx *ent.Tx) error {
		err := a.changeMembers(ctx, tx, tenantID, drives, func(ctx context.Context, tx *ent.Tx) ([]string, error) {
			g, err := groupOf(ctx, tx, tenantID, groupID)
			if err != nil {
				return nil, err
			}
			if err := noOtherDrive(ctx, tx, tenantID, groupID, drives); err != nil {
				return nil, err
			}
			ancestors, err := ancestorGroups(ctx, tx.Client(), tenantID, groupID)
			if err != nil {
				return nil, err
			}
			for _, id := range shared {
				if _, err := tx.Grant.Delete().Where(toGroup).Exec(db.InDrive(ctx, id)); err != nil {
					return nil, fmt.Errorf("failed to remove what was shared with the group: %w", err)
				}
			}
			if left, err := tx.Grant.Query().Where(toGroup).Exist(ctx); err != nil {
				return nil, err
			} else if left {
				return nil, errJustShared
			}
			if _, err := tx.PolicyGroup.Delete().Where(policygroup.GroupID(groupID)).Exec(ctx); err != nil {
				return nil, err
			}
			_, err = tx.GroupMember.Delete().Where(groupmember.Or(
				groupmember.GroupID(groupID),
				groupmember.And(groupmember.MemberType(string(authz.MemberGroup)), groupmember.MemberID(groupID)),
			)).Exec(ctx)
			if err != nil {
				return nil, fmt.Errorf("failed to remove the members of the group: %w", err)
			}
			audit.InTx(ctx, tx, audit.Event{Action: audit.GroupDeleted, Item: audit.Group(g.ID, g.Name)})
			return append(ancestors, groupID), nil
		})
		if err != nil {
			return err
		}
		return tx.Group.DeleteOneID(groupID).Exec(ctx) // last, because the flattened membership names it
	})
}

// RebuildClosure recomputes the flattened membership of every group in a
// tenant from the direct memberships. It is a repair tool, safe to run at any
// time.
func (a *Authorizer) RebuildClosure(ctx context.Context, tenantID string) error {
	return a.mutateMembership(ctx, tenantID, nil, func(ctx context.Context, tx *ent.Tx) ([]string, error) {
		return tx.Group.Query().Where(group.TenantID(tenantID)).IDs(ctx)
	})
}

// membershipChange changes memberships and returns the groups whose people may differ now.
type membershipChange func(ctx context.Context, tx *ent.Tx) ([]string, error)

// mutateMembership runs a membership change in a transaction. drives are the ones it might
// leave without anybody who manages them. Drives are always locked before the tenant,
// because whoever changes a drive holds its lock when they add a row that refers to the tenant.
func (a *Authorizer) mutateMembership(ctx context.Context, tenantID string, drives []string, change membershipChange) error {
	return a.db.LockDrives(ctx, drives, func(ctx context.Context, tx *ent.Tx) error {
		return a.changeMembers(ctx, tx, tenantID, drives, change)
	})
}

// changeMembers runs a membership change and then re-derives the closure for
// the groups it reports as affected. The tenant row is locked first, which
// serializes group edits within a tenant. They are rare next to checks, and it
// keeps the derived table consistent.
func (a *Authorizer) changeMembers(ctx context.Context, tx *ent.Tx, tenantID string, drives []string, change membershipChange) error {
	lock := tx.Tenant.Query().Where(tenant.ID(tenantID))
	if a.db.RowLocks() {
		lock = lock.ForUpdate()
	}
	if _, err := lock.Only(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: tenant", authz.ErrNotFound)
		}
		return err
	}

	before, err := managedDrives(ctx, tx, drives)
	if err != nil {
		return err
	}
	affected, err := change(ctx, tx)
	if err != nil {
		return err
	}
	changed, err := rebuildClosure(ctx, tx, tenantID, affected)
	if err != nil {
		return err
	}
	after, err := managedDrives(ctx, tx, drives)
	if err != nil {
		return err
	}
	for id := range before {
		if after[id] {
			continue
		}
		d, err := tx.Drive.Get(ctx, id)
		if err != nil {
			return err
		}
		if a.forProvider {
			audit.InTx(ctx, tx, audit.Event{Action: audit.DriveWithoutAdmin, Item: audit.Party{Type: "drive", ID: d.ID, Name: d.Name}})
			continue
		}
		return fmt.Errorf("%w: the shared drive “%s” would have no admin left; make someone else an admin first", authz.ErrInvalid, d.Name)
	}
	// What they can open may have changed anywhere.
	for chunk := range slices.Chunk(changed, closureBatch) {
		if err := tx.User.Update().Where(user.IDIn(chunk...)).AddAccessSeq(1).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// errJustShared is for the rare case that the group got access to one more drive while the
// drives it had were being locked.
var errJustShared = fmt.Errorf("%w: somebody has just shared something with this group; try again", authz.ErrConflict)

// managers matches grants that let a user or a group manage a shared drive for good.
func managers() predicate.Grant {
	return grant.And(
		grant.HasDriveWith(drive.TypeEQ(drive.TypeSHARED)),
		grant.HasResourceWith(driveitem.ParentIDIsNil()),
		grant.SubjectTypeIn(string(authz.SubjectUser), string(authz.SubjectGroup)),
		grant.ExpiresAtIsNil(),
	)
}

// managedThrough returns the shared drives that people manage by being in a group.
func managedThrough(ctx context.Context, c *ent.Client, tenantID, groupID string) ([]string, error) {
	groups, err := ancestorGroups(ctx, c, tenantID, groupID)
	if err != nil {
		return nil, err
	}
	rows, err := c.Grant.Query().
		Where(grant.TenantID(tenantID), managers(), grant.SubjectType(string(authz.SubjectGroup)), grant.SubjectIDIn(append(groups, groupID)...)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range rows {
		if authz.Capability(g.Caps).Has(authz.CapManage) {
			out = append(out, g.DriveID)
		}
	}
	return out, nil
}

// noOtherDrive refuses a change if the group manages a drive that isn't locked.
func noOtherDrive(ctx context.Context, tx *ent.Tx, tenantID, groupID string, locked []string) error {
	now, err := managedThrough(ctx, tx.Client(), tenantID, groupID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(now, func(id string) bool { return !slices.Contains(locked, id) }) {
		return errJustShared
	}
	return nil
}

// managedDrives returns which of some drives have somebody who manages them.
func managedDrives(ctx context.Context, tx *ent.Tx, drives []string) (map[string]bool, error) {
	managed := map[string]bool{}
	if len(drives) == 0 {
		return managed, nil
	}
	rows, err := tx.Grant.Query().Where(managers(), grant.DriveIDIn(drives...)).All(ctx)
	if err != nil {
		return nil, err
	}
	grants := make([]authz.Grant, 0, len(rows))
	for _, g := range rows {
		grants = append(grants, *grantFromEnt(g))
	}
	empty, err := emptyGroups(ctx, tx, grants)
	for i, g := range grants {
		if g.Caps.Has(authz.CapManage) && !(g.Subject.Type == authz.SubjectGroup && empty[g.Subject.ID]) {
			managed[rows[i].DriveID] = true
		}
	}
	return managed, err
}

func groupOf(ctx context.Context, tx *ent.Tx, tenantID, groupID string) (*ent.Group, error) {
	g, err := tx.Group.Query().Where(group.ID(groupID), group.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: group", authz.ErrNotFound)
	}
	return g, err
}

// memberNames returns what users or groups are called in the audit log, by ID. All of them
// have to be in the tenant.
func memberNames(ctx context.Context, tx *ent.Tx, tenantID string, mt authz.MemberType, ids []string) (map[string]string, error) {
	names := map[string]string{}
	switch mt {
	case authz.MemberUser:
		rows, err := tx.User.Query().Where(user.IDIn(ids...), user.TenantID(tenantID)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, u := range rows {
			names[u.ID] = u.Email
		}
	case authz.MemberGroup:
		rows, err := tx.Group.Query().Where(group.IDIn(ids...), group.TenantID(tenantID)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, g := range rows {
			names[g.ID] = g.Name
		}
	default:
		return nil, fmt.Errorf("%w: unknown member type %q", authz.ErrInvalid, mt)
	}
	for _, id := range ids {
		if _, ok := names[id]; !ok {
			return nil, fmt.Errorf("%w: %s", authz.ErrNotFound, strings.ToLower(string(mt)))
		}
	}
	return names, nil
}

func memberEvent(action audit.Action, g *ent.Group, mt authz.MemberType, id, name string) audit.Event {
	return audit.Event{Action: action, Item: audit.Group(g.ID, g.Name), Details: audit.Details{
		"member.type": string(mt), "member.id": id, "member.name": name,
	}}
}

// ancestorGroups returns every group that contains g, directly or through
// other groups.
func ancestorGroups(ctx context.Context, c *ent.Client, tenantID, g string) ([]string, error) {
	visited := map[string]struct{}{g: {}}
	var result []string
	frontier := []string{g}
	for len(frontier) > 0 {
		parents, err := c.GroupMember.Query().
			Where(groupmember.TenantID(tenantID), groupmember.MemberType(string(authz.MemberGroup)), groupmember.MemberIDIn(frontier...)).
			Select(groupmember.FieldGroupID).
			Strings(ctx)
		if err != nil {
			return nil, err
		}
		frontier = frontier[:0]
		for _, id := range parents {
			if _, seen := visited[id]; !seen {
				visited[id] = struct{}{}
				result = append(result, id)
				frontier = append(frontier, id)
			}
		}
	}
	return result, nil
}

// descendantUsers returns every user in g, directly or through nested groups.
func descendantUsers(ctx context.Context, tx *ent.Tx, tenantID, g string) (map[string]struct{}, error) {
	users := map[string]struct{}{}
	visited := map[string]struct{}{g: {}}
	frontier := []string{g}
	for len(frontier) > 0 {
		members, err := tx.GroupMember.Query().
			Where(groupmember.TenantID(tenantID), groupmember.GroupIDIn(frontier...)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		frontier = frontier[:0]
		for _, m := range members {
			switch authz.MemberType(m.MemberType) {
			case authz.MemberUser:
				users[m.MemberID] = struct{}{}
			case authz.MemberGroup:
				if _, seen := visited[m.MemberID]; !seen {
					visited[m.MemberID] = struct{}{}
					frontier = append(frontier, m.MemberID)
				}
			}
		}
	}
	return users, nil
}

// rebuildClosure re-derives the flattened membership of the given groups from
// the direct memberships and applies the difference. It returns the users who joined
// or left one of them, in the order of their IDs.
func rebuildClosure(ctx context.Context, tx *ent.Tx, tenantID string, groupIDs []string) ([]string, error) {
	changed := map[string]struct{}{}
	seen := map[string]struct{}{}
	for _, g := range groupIDs {
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}

		want, err := descendantUsers(ctx, tx, tenantID, g)
		if err != nil {
			return nil, err
		}
		have, err := tx.GroupClosure.Query().Where(groupclosure.GroupID(g)).Select(groupclosure.FieldUserID).Strings(ctx)
		if err != nil {
			return nil, err
		}

		haveSet := make(map[string]struct{}, len(have))
		var stale []string
		for _, u := range have {
			haveSet[u] = struct{}{}
			if _, ok := want[u]; !ok {
				stale = append(stale, u)
				changed[u] = struct{}{}
			}
		}
		for chunk := range slices.Chunk(stale, closureBatch) {
			if _, err := tx.GroupClosure.Delete().Where(groupclosure.GroupID(g), groupclosure.UserIDIn(chunk...)).Exec(ctx); err != nil {
				return nil, err
			}
		}

		var missing []*ent.GroupClosureCreate
		for u := range want {
			if _, ok := haveSet[u]; !ok {
				missing = append(missing, tx.GroupClosure.Create().SetTenantID(tenantID).SetGroupID(g).SetUserID(u))
				changed[u] = struct{}{}
			}
		}
		for chunk := range slices.Chunk(missing, closureBatch) {
			if err := tx.GroupClosure.CreateBulk(chunk...).Exec(ctx); err != nil {
				return nil, err
			}
		}
	}
	return slices.Sorted(maps.Keys(changed)), nil
}
