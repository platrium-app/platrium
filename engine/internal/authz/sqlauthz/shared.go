package sqlauthz

import (
	"context"
	"fmt"
	"slices"
	"time"

	"entgo.io/ent/dialect/sql"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/predicate"
)

const (
	defaultSharedPage = 50
	maxSharedPage     = 200
)

// SharedWithMe lists items shared directly with the principal or one of their
// groups. These are entry points: opening one shows its contents, so the
// result is never expanded into every file beneath a shared folder. That keeps
// the query a plain indexed lookup however large the shared trees are.
//
// Items in the principal's own drives are excluded, tenant-wide and public
// grants are not listed (they are discoverable through browsing), and an item
// shared several ways appears once with the union of the capabilities.
// An item already reachable through a shared ancestor still appears on its own.
func (a *Authorizer) SharedWithMe(ctx context.Context, p authz.Principal, limit int, after string) ([]authz.SharedItem, error) {
	if p.IsAnonymous() {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSharedPage
	}
	limit = min(limit, maxSharedPage)

	q := a.db.Grant.Query().Where(sharedWith(p)...)
	if after != "" {
		q = q.Where(grant.ResourceIDGT(after))
	}
	ids, err := q.Unique(true).
		Order(grant.ByResourceID()).
		Limit(limit).
		Select(grant.FieldResourceID).
		Strings(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list shared items: %w", err)
	}
	return a.sharedItems(ctx, p, ids)
}

// RecentlyShared lists what SharedWithMe does, but the latest first, without pages, and
// without what users gave themselves, such as a shared drive they created.
func (a *Authorizer) RecentlyShared(ctx context.Context, p authz.Principal, limit int) ([]authz.SharedItem, error) {
	if p.IsAnonymous() || limit <= 0 {
		return nil, nil
	}
	limit = min(limit, maxSharedPage)
	byOthers := append(sharedWith(p), grant.Or(grant.CreatedByIsNil(), grant.CreatedByNEQ(p.UserID)))
	var ids []string
	// An item can have several grants, so this may take more than one round.
	for offset, batch := 0, 2*limit; len(ids) < limit; offset += batch {
		found, err := a.db.Grant.Query().Where(byOthers...).
			Order(grant.ByCreatedAt(sql.OrderDesc()), grant.ByID()).
			Offset(offset).Limit(batch).
			Select(grant.FieldResourceID).Strings(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list shared items: %w", err)
		}
		for _, id := range found {
			if len(ids) < limit && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(found) < batch {
			break
		}
	}
	return a.sharedItems(ctx, p, ids)
}

// SharedRoots lists where p can look because of a grant to them or their groups.
func (a *Authorizer) SharedRoots(ctx context.Context, p authz.Principal) ([]authz.SharedRoot, error) {
	if p.IsAnonymous() {
		return nil, nil
	}
	rows, err := a.db.Grant.Query().Where(sharedWith(p)...).
		Select(grant.FieldDriveID, grant.FieldResourceID).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list shared items: %w", err)
	}
	seen := make(map[string]bool, len(rows))
	var out []authz.SharedRoot
	for _, g := range rows {
		if !seen[g.ResourceID] {
			seen[g.ResourceID] = true
			out = append(out, authz.SharedRoot{DriveID: g.DriveID, ItemID: g.ResourceID})
		}
	}
	return out, nil
}

// sharedWith matches the grants behind SharedWithMe.
func sharedWith(p authz.Principal) []predicate.Grant {
	return []predicate.Grant{
		grant.TenantID(p.TenantID),
		directlyShared(p),
		notExpired(time.Now().UTC()),
		grant.HasDriveWith(drive.Or(drive.OwnerIDIsNil(), drive.OwnerIDNEQ(p.UserID))),
	}
}

func (a *Authorizer) sharedItems(ctx context.Context, p authz.Principal, ids []string) ([]authz.SharedItem, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	grants, err := a.db.Grant.Query().
		Where(append(sharedWith(p), grant.ResourceIDIn(ids...))...).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load shared grants: %w", err)
	}
	caps := make(map[string]authz.Capability, len(ids))
	at := make(map[string]time.Time, len(ids))
	for _, g := range grants {
		caps[g.ResourceID] |= authz.Capability(g.Caps)
		if g.CreatedAt.After(at[g.ResourceID]) {
			at[g.ResourceID] = g.CreatedAt
		}
	}

	out := make([]authz.SharedItem, 0, len(ids))
	for _, id := range ids {
		role, _ := authz.Describe(caps[id])
		out = append(out, authz.SharedItem{ItemID: id, Caps: caps[id], Role: role, SharedAt: at[id]})
	}
	return out, nil
}

// directlyShared matches grants to the user or to one of their groups.
func directlyShared(p authz.Principal) predicate.Grant {
	preds := []predicate.Grant{
		grant.And(grant.SubjectType(string(authz.SubjectUser)), grant.SubjectID(p.UserID)),
	}
	if len(p.GroupIDs) > 0 {
		preds = append(preds, grant.And(grant.SubjectType(string(authz.SubjectGroup)), grant.SubjectIDIn(p.GroupIDs...)))
	}
	return grant.Or(preds...)
}
