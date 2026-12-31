//go:build ee

package eescim

import (
	"context"
	"fmt"
	"time"

	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/group"
	"platrium/internal/infra/db/ent/scimconnection"
	"platrium/internal/infra/db/ent/scimuser"
	"platrium/internal/orchestrator"
	"platrium/internal/secrets"
)

// Admin is how administrators decide which identity providers manage their users and groups
// by themselves. Like the orchestrators, every method checks the permission itself.
type Admin struct {
	db      *db.DB
	users   *identity.UserStore
	idps    *auth.IdpStore
	license *licensing.License
	// URL is what administrators enter at the provider.
	URL string
}

func NewAdmin(d *db.DB, us *identity.UserStore, is *auth.IdpStore, l *licensing.License, appURL string) *Admin {
	return &Admin{db: d, users: us, idps: is, license: l, URL: address(appURL)}
}

// Connection is an identity provider, and what it manages.
type Connection struct {
	*auth.IdpProvider
	// On says that it can manage its users and groups. The rest is empty if not.
	On             bool
	TokenPrefix    string
	TokenCreatedAt time.Time
	LastUsedAt     *time.Time
	// Users and Groups are how many it manages.
	Users, Groups int
}

func (a *Admin) require(ctx context.Context, p authz.Principal) error {
	return orchestrator.Require(ctx, a.users, p, authz.PermIdpManage)
}

// List returns the external identity providers of the organization.
func (a *Admin) List(ctx context.Context, p authz.Principal) ([]*Connection, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	idps, err := a.idps.ListForTenant(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	out := []*Connection{}
	for _, idp := range idps {
		if idp.IsLocal() {
			continue
		}
		c, err := a.connection(ctx, idp)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (a *Admin) connection(ctx context.Context, idp *auth.IdpProvider) (*Connection, error) {
	c := &Connection{IdpProvider: idp}
	row, err := a.db.ScimConnection.Query().Where(scimconnection.IdpID(idp.ID)).Only(ctx)
	if err == nil {
		c.On, c.TokenPrefix, c.TokenCreatedAt, c.LastUsedAt = true, row.TokenPrefix, row.TokenCreatedAt, row.LastUsedAt
	} else if !ent.IsNotFound(err) {
		return nil, fmt.Errorf("failed to read a connection: %w", err)
	}
	if c.Users, err = a.db.ScimUser.Query().Where(scimuser.IdpID(idp.ID), scimuser.RemovedAtIsNil()).Count(ctx); err != nil {
		return nil, fmt.Errorf("failed to count users: %w", err)
	}
	if c.Groups, err = a.db.Group.Query().Where(group.IdpID(idp.ID)).Count(ctx); err != nil {
		return nil, fmt.Errorf("failed to count groups: %w", err)
	}
	return c, nil
}

func (a *Admin) external(ctx context.Context, p authz.Principal, id string) (*auth.IdpProvider, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	idp, err := a.idps.GetInTenant(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	if idp.IsLocal() {
		return nil, fmt.Errorf("%w: Platrium itself manages the users of the built-in provider", identity.ErrNotFound)
	}
	return idp, nil
}

// CreateToken lets a provider manage its users and groups with a new token, which is only
// shown now. A token that it had stops working.
func (a *Admin) CreateToken(ctx context.Context, p authz.Principal, id string) (string, *Connection, error) {
	idp, err := a.external(ctx, p, id)
	if err != nil {
		return "", nil, err
	}
	if err := a.license.Require(ctx, licensing.Provisioning); err != nil {
		return "", nil, err
	}
	token := secrets.NewToken(tokenPrefix)
	hash, prefix := secrets.HashToken(token), token[:len(tokenPrefix)+4]
	err = a.db.WithTx(ctx, func(tx *ent.Tx) error {
		action := audit.ProvisioningTokenChanged
		n, err := tx.ScimConnection.Update().Where(scimconnection.IdpID(id)).
			SetTokenHash(hash).SetTokenPrefix(prefix).SetTokenCreatedAt(time.Now().UTC()).ClearLastUsedAt().Save(ctx)
		if err == nil && n == 0 {
			action = audit.ProvisioningEnabled
			err = tx.ScimConnection.Create().SetTenantID(p.TenantID).SetIdpID(id).SetTokenHash(hash).SetTokenPrefix(prefix).Exec(ctx)
		}
		if err != nil {
			return fmt.Errorf("failed to save a token: %w", err)
		}
		audit.InTx(ctx, tx, audit.Event{Action: action, Item: idp.Party()})
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	c, err := a.connection(ctx, idp)
	return token, c, err
}

// Disable stops a provider from managing its users and groups. They all stay as they are.
func (a *Admin) Disable(ctx context.Context, p authz.Principal, id string) (*Connection, error) {
	idp, err := a.external(ctx, p, id)
	if err != nil {
		return nil, err
	}
	err = a.db.WithTx(ctx, func(tx *ent.Tx) error {
		n, err := tx.ScimConnection.Delete().Where(scimconnection.IdpID(id)).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to delete a connection: %w", err)
		}
		if n > 0 {
			audit.InTx(ctx, tx, audit.Event{Action: audit.ProvisioningDisabled, Item: idp.Party()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return a.connection(ctx, idp)
}
