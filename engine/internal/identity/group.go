package identity

import (
	"context"
	"fmt"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"

	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/group"
	"platrium/internal/infra/db/ent/groupclosure"
	"platrium/internal/infra/db/ent/groupmember"
	"platrium/internal/infra/db/ent/idpprovider"
	"platrium/internal/infra/db/ent/predicate"
)

// Group is a group within a tenant. One of the LOCAL provider is managed in Platrium, any
// other mirrors a group of its IdP.
type Group struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id"`
	IdpID      string    `json:"idp_id"`
	ExternalID string    `json:"external_id"`
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"created_at"`
}

// GroupStore manages Group records.
type GroupStore struct {
	db *db.DB
}

func NewGroupStore(d *db.DB) *GroupStore {
	return &GroupStore{db: d}
}

// CreateGroupTx creates a group within a provided transaction. The IdP must
// belong to the same tenant as the group.
func (r *GroupStore) CreateGroupTx(ctx context.Context, tx *ent.Tx, tenantId, idpId, externalId, name string) (*Group, error) {
	if ok, err := tx.IdpProvider.Query().Where(idpprovider.ID(idpId), idpprovider.TenantID(tenantId)).Exist(ctx); err != nil {
		return nil, fmt.Errorf("failed to look up idp: %w", err)
	} else if !ok {
		return nil, fmt.Errorf("%w: idp not found in tenant", ErrNotFound)
	}

	g, err := tx.Group.Create().
		SetTenantID(tenantId).
		SetIdpID(idpId).
		SetExternalID(externalId).
		SetName(name).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: a group with this externalId already exists for the idp: %v", ErrConflict, err)
		}
		return nil, fmt.Errorf("failed to create group: %w", err)
	}

	return groupFromEnt(g), nil
}

func groupFromEnt(g *ent.Group) *Group {
	return &Group{ID: g.ID, TenantID: g.TenantID, IdpID: g.IdpID, ExternalID: g.ExternalID, Name: g.Name, CreatedAt: g.CreatedAt}
}

// GetByIDs returns the groups with the given IDs that belong to the tenant,
// keyed by ID. Unknown IDs, and IDs from other tenants, are simply absent.
func (r *GroupStore) GetByIDs(ctx context.Context, tenantID string, ids []string) (map[string]*Group, error) {
	out := make(map[string]*Group, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.db.Group.Query().Where(group.IDIn(ids...), group.TenantID(tenantID)).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch groups: %w", err)
	}
	for _, g := range rows {
		out[g.ID] = groupFromEnt(g)
	}
	return out, nil
}

// Search finds groups in a tenant by name, case-insensitively, ordered by name.
func (r *GroupStore) Search(ctx context.Context, tenantID, query string, limit int) ([]*Group, error) {
	query = strings.TrimSpace(query)
	if query == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := r.db.Group.Query().
		Where(group.TenantID(tenantID), group.NameContainsFold(query)).
		Order(group.ByName(), group.ByID()).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to search groups: %w", err)
	}
	out := make([]*Group, 0, len(rows))
	for _, g := range rows {
		out = append(out, groupFromEnt(g))
	}
	return out, nil
}

// GroupFilter narrows a listing of a tenant's groups. Zero fields match everything.
type GroupFilter struct {
	Search  string // matches the name, case-insensitively
	GroupID string // only groups that are directly in this one
}

// GroupCursor is the position after which a listing resumes, as UserCursor is for users.
type GroupCursor struct {
	Name string
	ID   string
}

// GroupListItem is a group with where it comes from and how many people are in it, also
// through groups that are in it.
type GroupListItem struct {
	*Group
	IdpName   string
	IdpType   string // LOCAL, OIDC or SAML (see auth.IdpType)
	UserCount int
}

func groupPredicates(tenantID string, f GroupFilter) []predicate.Group {
	preds := []predicate.Group{group.TenantID(tenantID)}
	if q := strings.TrimSpace(f.Search); q != "" {
		preds = append(preds, group.NameContainsFold(q))
	}
	if f.GroupID != "" {
		preds = append(preds, predicate.Group(inGroup(group.FieldID, f.GroupID, authz.MemberGroup)))
	}
	return preds
}

// inGroup matches rows whose ID is directly in a group.
func inGroup(idField, groupID string, memberType authz.MemberType) func(*sql.Selector) {
	return func(s *sql.Selector) {
		m := sql.Table(groupmember.Table)
		s.Where(sql.In(s.C(idField), sql.Select(m.C(groupmember.FieldMemberID)).From(m).Where(sql.And(
			sql.EQ(m.C(groupmember.FieldGroupID), groupID),
			sql.EQ(m.C(groupmember.FieldMemberType), string(memberType)),
		))))
	}
}

// List returns up to limit of a tenant's groups in a stable order, starting after the
// cursor when given.
func (r *GroupStore) List(ctx context.Context, tenantID string, f GroupFilter, after *GroupCursor, limit int) ([]*GroupListItem, error) {
	if limit <= 0 {
		return nil, nil
	}
	preds := groupPredicates(tenantID, f)
	if after != nil {
		preds = append(preds, group.Or(group.NameGT(after.Name), group.And(group.NameEQ(after.Name), group.IDGT(after.ID))))
	}
	return r.items(ctx, r.db.Group.Query().Where(preds...).Order(group.ByName(), group.ByID()).Limit(limit))
}

// Count returns how many of a tenant's groups match the filter.
func (r *GroupStore) Count(ctx context.Context, tenantID string, f GroupFilter) (int, error) {
	n, err := r.db.Group.Query().Where(groupPredicates(tenantID, f)...).Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to count groups: %w", err)
	}
	return n, nil
}

// GetItem fetches one group of the tenant.
func (r *GroupStore) GetItem(ctx context.Context, tenantID, id string) (*GroupListItem, error) {
	items, err := r.items(ctx, r.db.Group.Query().Where(group.ID(id), group.TenantID(tenantID)))
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: group", ErrNotFound)
	}
	return items[0], nil
}

func (r *GroupStore) items(ctx context.Context, q *ent.GroupQuery) ([]*GroupListItem, error) {
	rows, err := q.WithIdp().All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list groups: %w", err)
	}
	ids := make([]string, len(rows))
	for i, g := range rows {
		ids[i] = g.ID
	}
	var counts []struct {
		GroupID string `json:"group_id"`
		Count   int    `json:"count"`
	}
	if err := r.db.GroupClosure.Query().Where(groupclosure.GroupIDIn(ids...)).
		GroupBy(groupclosure.FieldGroupID).Aggregate(ent.Count()).Scan(ctx, &counts); err != nil {
		return nil, fmt.Errorf("failed to count the people in groups: %w", err)
	}
	people := make(map[string]int, len(counts))
	for _, c := range counts {
		people[c.GroupID] = c.Count
	}
	out := make([]*GroupListItem, 0, len(rows))
	for _, g := range rows {
		it := &GroupListItem{Group: groupFromEnt(g), UserCount: people[g.ID]}
		if idp := g.Edges.Idp; idp != nil {
			it.IdpName, it.IdpType = idp.Name, string(idp.Type)
		}
		out = append(out, it)
	}
	return out, nil
}

// NameTakenTx reports whether another group of the tenant has a name, whatever its case.
func (r *GroupStore) NameTakenTx(ctx context.Context, tx *ent.Tx, tenantID, name, exceptID string) (bool, error) {
	return tx.Group.Query().Where(group.TenantID(tenantID), group.NameEqualFold(name), group.IDNEQ(exceptID)).Exist(ctx)
}

// RenameTx changes the name of a group. Whether the caller may is decided by the caller.
func (r *GroupStore) RenameTx(ctx context.Context, tx *ent.Tx, tenantID, id, name string) error {
	return tx.Group.Update().Where(group.ID(id), group.TenantID(tenantID)).SetName(name).Exec(ctx)
}
