// Package tenants lets the administrators of a server add organizations to it, and limit
// how much each of them may store.
package tenants

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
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
	db      *db.DB
	users   *identity.UserStore
	setup   *orchestrator.TenantOrchestrator
	license *licensing.License
}

func NewAdmin(d *db.DB, us *identity.UserStore, to *orchestrator.TenantOrchestrator, l *licensing.License) *Admin {
	return &Admin{db: d, users: us, setup: to, license: l}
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

// change is require for what needs the feature in the license.
func (a *Admin) change(ctx context.Context, p authz.Principal) error {
	if err := a.require(ctx, p); err != nil {
		return err
	}
	return a.license.Require(ctx, licensing.Tenants)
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
	if err := a.change(ctx, p); err != nil {
		return nil, err
	}
	if err := orchestrator.CheckLimit(n.StorageLimit); err != nil {
		return nil, err
	}
	withLimit := func(ctx context.Context, provision func(*ent.Tx) error) error {
		return a.db.WithTx(ctx, func(tx *ent.Tx) error {
			if err := provision(tx); err != nil {
				return err
			}
			created, err := tx.Tenant.Query().Where(tenant.Alias(identity.NormalizeAlias(n.Alias))).Only(ctx)
			if err != nil {
				return err
			}
			e := event(audit.TenantCreated, created)
			e.Details["alias"], e.Details["administrator"] = created.Alias, n.AdminEmail
			if n.StorageLimit != nil {
				e.Details["storage_limit"] = strconv.FormatInt(*n.StorageLimit, 10)
				if err := tx.Tenant.UpdateOne(created).SetStorageLimit(*n.StorageLimit).Exec(ctx); err != nil {
					return err
				}
			}
			audit.InTx(ctx, tx, e) // the new organization has no audit log yet
			return nil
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
	if err := a.change(ctx, p); err != nil {
		return nil, err
	}
	name, err := identity.TenantName(name)
	if err != nil {
		return nil, err
	}
	if err := orchestrator.CheckLimit(limit); err != nil {
		return nil, err
	}
	err = a.db.WithTx(ctx, func(tx *ent.Tx) error {
		t, err := load(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		e := event(audit.TenantChanged, t)
		e.Details.Change("name", t.Name, name)
		e.Details.Change("storage_limit", t.StorageLimit, limit)
		if len(e.Details) > 0 {
			audit.InTx(ctx, tx, e)
			if t.NativeSlot == nil {
				e.TenantID = t.ID // it should know as well
				audit.InTx(ctx, tx, e)
			}
		}
		upd := tx.Tenant.UpdateOne(t).SetName(name).ClearStorageLimit()
		if limit != nil {
			upd.SetStorageLimit(*limit)
		}
		if err := upd.Exec(ctx); err != nil {
			return fmt.Errorf("failed to save a tenant: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return a.get(ctx, id)
}

// event is something that an administrator of the server did with an organization.
func event(action audit.Action, t *ent.Tenant) audit.Event {
	return audit.Event{
		Action: action, TenantID: audit.Native, Item: audit.Party{Type: "organization", ID: t.ID, Name: t.Name}, Details: audit.Details{},
	}
}

func load(ctx context.Context, c *ent.Client, id string) (*ent.Tenant, error) {
	t, err := c.Tenant.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: tenant", authz.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read a tenant: %w", err)
	}
	return t, nil
}

func (a *Admin) get(ctx context.Context, id string) (*Tenant, error) {
	t, err := load(ctx, a.db.Client, id)
	if err != nil {
		return nil, err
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
