// Package tenants lets the administrators of a server add organizations to it, and limit
// how much each of them may store.
package tenants

import (
	"context"
	"fmt"
	"time"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/tenant"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/orchestrator"
)

// Admin manages the organizations of a server. It checks the permission itself.
type Admin struct {
	db    *db.DB
	users *identity.UserStore
	setup *orchestrator.TenantOrchestrator
}

func NewAdmin(d *db.DB, us *identity.UserStore, to *orchestrator.TenantOrchestrator) *Admin {
	return &Admin{db: d, users: us, setup: to}
}

// Tenant is an organization as an administrator of the server sees it: how large it is,
// and nothing that is in it.
type Tenant struct {
	ID, Alias, Name string
	IsNative        bool
	CreatedAt       time.Time
	UserCount       int
	StorageUsed     int64
	StorageLimit    *int64 // nil means unlimited
}

// New is what it takes to add an organization.
type New struct {
	Name, Alias                          string
	AdminName, AdminEmail, AdminPassword string
	StorageLimit                         *int64
}

// Limit is how much all drives of a tenant may hold together. It is an fsops.TenantLimit.
func Limit(ctx context.Context, c *ent.Client, tenantID string) (*int64, error) {
	t, err := c.Tenant.Query().Where(tenant.ID(tenantID)).Select(tenant.FieldStorageLimit).Only(ctx)
	if err != nil {
		return nil, err
	}
	return t.StorageLimit, nil
}

func (a *Admin) require(ctx context.Context, p authz.Principal) error {
	return orchestrator.Require(ctx, a.users, p, authz.PermTenantsManage)
}

// List returns every organization, by name.
func (a *Admin) List(ctx context.Context, p authz.Principal) ([]*Tenant, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	rows, err := a.db.Tenant.Query().Order(tenant.ByName(), tenant.ByID()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list tenants: %w", err)
	}
	return a.describe(ctx, rows...)
}

// Create adds an organization with its first administrator.
func (a *Admin) Create(ctx context.Context, p authz.Principal, n New) (*Tenant, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	if err := orchestrator.CheckLimit(n.StorageLimit); err != nil {
		return nil, err
	}
	withLimit := func(ctx context.Context, provision func(*ent.Tx) error) error {
		return a.db.WithTx(ctx, func(tx *ent.Tx) error {
			if err := provision(tx); err != nil || n.StorageLimit == nil {
				return err
			}
			return tx.Tenant.Update().Where(tenant.Alias(identity.NormalizeAlias(n.Alias))).SetStorageLimit(*n.StorageLimit).Exec(ctx)
		})
	}
	t, err := a.setup.ProvisionNewTenant(ctx, withLimit, orchestrator.NewTenant{
		Name: n.Name, Alias: n.Alias, AdminName: n.AdminName, AdminEmail: n.AdminEmail, AdminPassword: n.AdminPassword,
	})
	if err != nil {
		return nil, err
	}
	return a.get(ctx, t.ID)
}

// Update replaces the name and the limit of an organization.
func (a *Admin) Update(ctx context.Context, p authz.Principal, id, name string, limit *int64) (*Tenant, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	name, err := identity.TenantName(name)
	if err != nil {
		return nil, err
	}
	if err := orchestrator.CheckLimit(limit); err != nil {
		return nil, err
	}
	upd := a.db.Tenant.Update().Where(tenant.ID(id)).SetName(name).ClearStorageLimit()
	if limit != nil {
		upd.SetStorageLimit(*limit)
	}
	if err := upd.Exec(ctx); err != nil {
		return nil, fmt.Errorf("failed to save a tenant: %w", err)
	}
	return a.get(ctx, id)
}

func (a *Admin) get(ctx context.Context, id string) (*Tenant, error) {
	t, err := a.db.Tenant.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: tenant", authz.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read a tenant: %w", err)
	}
	out, err := a.describe(ctx, t)
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// describe adds how large the organizations are.
func (a *Admin) describe(ctx context.Context, rows ...*ent.Tenant) ([]*Tenant, error) {
	ids := make([]string, len(rows))
	for i, t := range rows {
		ids[i] = t.ID
	}
	used, err := fsops.StorageByTenant(ctx, a.db.Client, ids...)
	if err != nil {
		return nil, err
	}
	var counts []struct {
		TenantID string `json:"tenant_id"`
		Count    int    `json:"count"`
	}
	if err := a.db.User.Query().Where(user.TenantIDIn(ids...)).GroupBy(user.FieldTenantID).Aggregate(ent.Count()).Scan(ctx, &counts); err != nil {
		return nil, fmt.Errorf("failed to count the users of tenants: %w", err)
	}
	users := make(map[string]int, len(counts))
	for _, c := range counts {
		users[c.TenantID] = c.Count
	}
	out := make([]*Tenant, len(rows))
	for i, t := range rows {
		out[i] = &Tenant{
			ID: t.ID, Alias: t.Alias, Name: t.Name, IsNative: t.NativeSlot != nil, CreatedAt: t.CreatedAt,
			UserCount: users[t.ID], StorageUsed: used[t.ID], StorageLimit: t.StorageLimit,
		}
	}
	return out, nil
}
