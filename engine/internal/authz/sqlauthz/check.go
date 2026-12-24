package sqlauthz

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/predicate"
)

const (
	// itemChunk and grantChunk bound the number of bound parameters per
	// statement, well under every backend's limit.
	itemChunk  = 500
	grantChunk = 1000
	// maxAncestorDepth backstops the recursive walk. The tree is acyclic by
	// construction, so this only limits damage from corruption.
	maxAncestorDepth = 1024
)

// Check reports whether p holds every capability in need on the item.
func (a *Authorizer) Check(ctx context.Context, p authz.Principal, itemID string, need authz.Capability) (bool, error) {
	caps, err := a.Caps(ctx, p, itemID)
	if err != nil {
		return false, err
	}
	return caps != 0 && caps.Has(need), nil
}

// Caps returns the capabilities p holds on an item.
func (a *Authorizer) Caps(ctx context.Context, p authz.Principal, itemID string) (authz.Capability, error) {
	m, err := a.CapsMany(ctx, p, []string{itemID})
	if err != nil {
		return 0, err
	}
	return m[itemID], nil
}

// CapsMany returns the capabilities p holds on each item, in as few round
// trips as possible: one ancestor walk covers every item in a chunk, and one
// grant query covers every ancestor found.
//
// How an item's capabilities are decided:
//  1. The item must exist and, for a signed-in principal, be in their tenant.
//  2. The drive owner holds every capability.
//  3. Otherwise, the union of every unexpired grant that matches the principal
//     (their user, their groups, their tenant, or PUBLIC) on the item or on any
//     ancestor, up to the first item that does not inherit.
//  4. Past that point, a restriction hides ancestors' grants from everyone
//     except managers: a grant that carries MANAGE (a Drive Admin) still applies
//     in full. Restricting an item cuts out members, never the drive's admins.
//  5. The root of a private drive never carries SHARE or MANAGE, for anyone
//     (see withholdPrivateRootSharing).
//  6. An item in the trash, or inside something that is, yields nothing, owner
//     included. TrashCapsMany answers for those.
//
// Items that do not exist or are not visible yield no capabilities and no
// error, so callers cannot probe for existence.
func (a *Authorizer) CapsMany(ctx context.Context, p authz.Principal, itemIDs []string) (map[string]authz.Capability, error) {
	return a.capsMany(ctx, p, itemIDs, live)
}

// TrashCapsMany answers for items that are themselves in the trash, as if
// nothing were. Every other item yields no capabilities.
func (a *Authorizer) TrashCapsMany(ctx context.Context, p authz.Principal, itemIDs []string) (map[string]authz.Capability, error) {
	return a.capsMany(ctx, p, itemIDs, trashed)
}

// scope picks the items a capability check answers for, by their chain of
// ancestors (the item itself first).
type scope func(chain []hop) bool

// live is an item with nothing in the trash from itself up to its drive.
func live(chain []hop) bool {
	return !slices.ContainsFunc(chain, func(h hop) bool { return h.trashed })
}

// trashed is an item that was itself put in the trash.
func trashed(chain []hop) bool { return len(chain) > 0 && chain[0].trashed }

func (a *Authorizer) capsMany(ctx context.Context, p authz.Principal, itemIDs []string, in scope) (map[string]authz.Capability, error) {
	out := make(map[string]authz.Capability, len(itemIDs))
	ids := make([]string, 0, len(itemIDs))
	for _, id := range itemIDs {
		if _, seen := out[id]; !seen {
			out[id] = 0
			ids = append(ids, id)
		}
	}

	for chunk := range slices.Chunk(ids, itemChunk) {
		if err := a.capsChunk(ctx, p, chunk, in, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// withholdPrivateRootSharing removes the capabilities that open a private
// drive to others, from everyone, owner included. A private drive is the
// owner's alone; its contents can be shared, but the drive itself cannot.
//
// This is the one place the rule lives. Every sharing operation requires SHARE
// or MANAGE on its item, so enforcing it here covers granting, revoking,
// listing, general access and inheritance, and clients that offer sharing only
// where SHARE is held never show it for a private drive.
//
// It reads the items and drives capsChunk already loaded, so it costs no query.
// Anonymous principals have no drives loaded and are skipped: public access is
// Viewer-only (see the levels table), so they never hold SHARE or MANAGE.
func withholdPrivateRootSharing(items []*ent.DriveItem, drives map[string]*ent.Drive, out map[string]authz.Capability) {
	const sharing = authz.CapShare | authz.CapManage
	for _, it := range items {
		if it.ParentID != nil {
			continue
		}
		if d := drives[it.DriveID]; d != nil && d.Type == drive.TypePRIVATE {
			out[it.ID] = out[it.ID].Without(sharing)
		}
	}
}

func (a *Authorizer) capsChunk(ctx context.Context, p authz.Principal, ids []string, in scope, out map[string]authz.Capability) error {
	q := a.db.DriveItem.Query().Where(driveitem.IDIn(ids...))
	if p.TenantID != "" {
		q = q.Where(driveitem.TenantID(p.TenantID)) // tenant isolation
	}
	items, err := q.Select(driveitem.FieldID, driveitem.FieldDriveID, driveitem.FieldParentID).All(ctx)
	if err != nil {
		return fmt.Errorf("failed to load items: %w", err)
	}
	if len(items) == 0 {
		return nil
	}

	// Everyone needs the ancestors, the owner too: what is in the trash is out
	// of reach whoever asks.
	found := make([]string, len(items))
	for i, it := range items {
		found[i] = it.ID
	}
	chains, err := a.ancestorChains(ctx, found)
	if err != nil {
		return err
	}
	items = slices.DeleteFunc(items, func(it *ent.DriveItem) bool {
		chain := chains[it.ID] // starts with the item, unless it was purged since it was loaded
		return len(chain) == 0 || !in(chain)
	})
	if len(items) == 0 {
		return nil
	}

	// Drives say who owns an item and whether it is private. An anonymous
	// principal owns nothing and holds no sharing capabilities, so skip them.
	drives := map[string]*ent.Drive{}
	if !p.IsAnonymous() {
		driveIDs := make([]string, 0, len(items))
		for _, it := range items {
			driveIDs = append(driveIDs, it.DriveID)
		}
		rows, err := a.db.Drive.Query().
			Where(drive.IDIn(driveIDs...)).
			Select(drive.FieldID, drive.FieldOwnerID, drive.FieldType).
			All(ctx)
		if err != nil {
			return fmt.Errorf("failed to load drives: %w", err)
		}
		for _, d := range rows {
			drives[d.ID] = d
		}
	}

	// Drive owners hold every capability on their drive. Only user-owned drives
	// have an implicit owner; a tenant-owned drive grants access through grants
	// alone.
	pending := make(map[string][]hop, len(items))
	for _, it := range items {
		if d := drives[it.DriveID]; d != nil && d.OwnerID != nil && *d.OwnerID == p.UserID {
			out[it.ID] = authz.AllCaps
			continue
		}
		pending[it.ID] = chains[it.ID]
	}
	if len(pending) > 0 {
		if err := a.grantCaps(ctx, p, pending, out); err != nil {
			return err
		}
	}

	withholdPrivateRootSharing(items, drives, out)
	return nil
}

// grantCaps decides the capabilities of items that have no owner shortcut, from
// the grants on them and on their ancestors.
func (a *Authorizer) grantCaps(ctx context.Context, p authz.Principal, chains map[string][]hop, out map[string]authz.Capability) error {
	// One grant lookup for every ancestor of every pending item.
	seen := map[string]struct{}{}
	var resourceIDs []string
	for _, chain := range chains {
		for _, h := range chain {
			if _, ok := seen[h.id]; !ok {
				seen[h.id] = struct{}{}
				resourceIDs = append(resourceIDs, h.id)
			}
		}
	}

	byResource := map[string]authz.Capability{}
	managerOnly := map[string]authz.Capability{} // the same, counting only grants that carry MANAGE
	publicOK := map[string]bool{}                // tenant -> allows public sharing, looked up only if a public grant turns up
	now := time.Now().UTC()
	for chunk := range slices.Chunk(resourceIDs, grantChunk) {
		grants, err := a.db.Grant.Query().
			Where(grant.ResourceIDIn(chunk...), subjectMatches(p), notExpired(now)).
			All(ctx)
		if err != nil {
			return fmt.Errorf("failed to load grants: %w", err)
		}
		for _, g := range grants {
			if g.SubjectType == string(authz.SubjectPublic) {
				ok, err := a.publicAllowed(ctx, publicOK, g.TenantID)
				if err != nil {
					return err
				}
				if !ok {
					continue // the tenant turned public sharing off
				}
			}
			caps := authz.Capability(g.Caps)
			byResource[g.ResourceID] |= caps
			if survivesRestriction(caps) {
				managerOnly[g.ResourceID] |= caps
			}
		}
	}

	for origin, chain := range chains {
		var caps authz.Capability
		for _, h := range chain {
			if h.cut {
				caps |= managerOnly[h.id]
			} else {
				caps |= byResource[h.id]
			}
		}
		out[origin] = caps
	}
	return nil
}

// survivesRestriction is the one definition of what a restriction (an item that
// does not inherit) leaves in place: only grants that carry MANAGE, a Drive
// Admin's, still apply from above it. Both the capability check and the list of
// inherited grants use it, so they cannot disagree.
func survivesRestriction(caps authz.Capability) bool { return caps.Has(authz.CapManage) }

// hop is one item on an ancestor chain.
type hop struct {
	id string
	// cut is true when a restriction (an item that does not inherit) lies
	// between this ancestor and the item the chain starts from. Only managers'
	// grants count on a cut hop.
	cut bool
	// trashed is true for an item that was itself put in the trash.
	trashed bool
}

// ancestorChains returns, for each item, its own ID followed by its ancestors'
// IDs up to the drive root. Each ancestor is marked cut if a restriction lies
// between it and the item.
//
// This is the only raw SQL on the check path: a recursive CTE, identical on
// Postgres, MySQL 8+, MariaDB 10.2+ and SQLite. One statement walks every
// item's chain at once, tenant-scoped at every hop. cut and trashed are carried
// as 0 or 1 so the same text works on every dialect.
func (a *Authorizer) ancestorChains(ctx context.Context, ids []string) (map[string][]hop, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	query := a.db.Rebind(`
WITH RECURSIVE anc(origin, id, parent_id, tenant_id, inherit, trashed, cut, depth) AS (
	SELECT id, id, parent_id, tenant_id, inherit_perms,
		CASE WHEN trashed_at IS NULL THEN 0 ELSE 1 END, 0, 0
	FROM drive_items WHERE id IN (` + placeholders + `)
	UNION ALL
	SELECT a.origin, p.id, p.parent_id, p.tenant_id, p.inherit_perms,
		CASE WHEN p.trashed_at IS NULL THEN 0 ELSE 1 END,
		CASE WHEN a.cut = 1 OR a.inherit = ? THEN 1 ELSE 0 END, a.depth + 1
	FROM drive_items p
	JOIN anc a ON p.id = a.parent_id AND p.tenant_id = a.tenant_id
	WHERE a.depth < ?
)
SELECT origin, id, cut, trashed FROM anc ORDER BY origin, depth`)

	args := make([]any, 0, len(ids)+2)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, false, maxAncestorDepth)

	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to walk ancestors: %w", err)
	}
	defer rows.Close()

	chains := make(map[string][]hop, len(ids))
	for rows.Next() {
		var origin, id string
		var cut, inTrash int
		if err := rows.Scan(&origin, &id, &cut, &inTrash); err != nil {
			return nil, fmt.Errorf("failed to scan ancestor: %w", err)
		}
		chains[origin] = append(chains[origin], hop{id: id, cut: cut == 1, trashed: inTrash == 1})
	}
	return chains, rows.Err()
}

// subjectMatches selects grants that apply to p: PUBLIC always; and, for a
// signed-in principal, their user, their groups and their tenant.
func subjectMatches(p authz.Principal) predicate.Grant {
	preds := []predicate.Grant{grant.SubjectType(string(authz.SubjectPublic))}
	if p.UserID != "" {
		preds = append(preds, grant.And(grant.SubjectType(string(authz.SubjectUser)), grant.SubjectID(p.UserID)))
	}
	if len(p.GroupIDs) > 0 {
		preds = append(preds, grant.And(grant.SubjectType(string(authz.SubjectGroup)), grant.SubjectIDIn(p.GroupIDs...)))
	}
	if p.UserID != "" && p.TenantID != "" {
		preds = append(preds, grant.And(grant.SubjectType(string(authz.SubjectTenant)), grant.SubjectID(p.TenantID)))
	}
	return grant.Or(preds...)
}

func notExpired(now time.Time) predicate.Grant {
	return grant.Or(grant.ExpiresAtIsNil(), grant.ExpiresAtGT(now))
}

// publicAllowed reports whether a tenant currently allows public sharing,
// caching the answer for the duration of one evaluation. Turning the setting
// off ends all public access at once, without touching the grants.
func (a *Authorizer) publicAllowed(ctx context.Context, cache map[string]bool, tenantID string) (bool, error) {
	if ok, seen := cache[tenantID]; seen {
		return ok, nil
	}
	t, err := a.db.Tenant.Get(ctx, tenantID)
	if err != nil {
		if ent.IsNotFound(err) {
			cache[tenantID] = false
			return false, nil
		}
		return false, fmt.Errorf("failed to load tenant: %w", err)
	}
	cache[tenantID] = t.AllowPublicSharing
	return t.AllowPublicSharing, nil
}
