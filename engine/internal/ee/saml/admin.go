//go:build ee

package eesaml

import (
	"context"

	"platrium/internal/auth"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

// Admin is how administrators set up SAML. Like the orchestrators, every method checks the
// permission itself. What all identity providers share is in orchestrator.IdpAdmin.
type Admin struct {
	*Store
	users   *identity.UserStore
	license *licensing.License
}

func NewAdmin(s *Store, us *identity.UserStore, l *licensing.License) *Admin {
	return &Admin{Store: s, users: us, license: l}
}

func (a *Admin) require(ctx context.Context, p authz.Principal) error {
	return orchestrator.Require(ctx, a.users, p, authz.PermIdpManage)
}

// NewID returns the ID that a new provider will have, so the addresses can be entered there first.
func (a *Admin) NewID(ctx context.Context, p authz.Principal) (string, error) {
	if err := a.require(ctx, p); err != nil {
		return "", err
	}
	return NewID(), nil
}

// Check says what the metadata of a provider has in it, before anything is saved.
func (a *Admin) Check(ctx context.Context, p authz.Principal, from Source) (*Provider, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	provider, _, err := a.Read(ctx, from)
	return provider, err
}

func (a *Admin) Get(ctx context.Context, p authz.Principal, id string) (*Connection, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	return a.get(ctx, p, id)
}

func (a *Admin) get(ctx context.Context, p authz.Principal, id string) (*Connection, error) {
	if _, err := a.idps.GetInTenant(ctx, p.TenantID, id); err != nil {
		return nil, err
	}
	return a.Store.Get(ctx, id)
}

func (a *Admin) Create(ctx context.Context, p authz.Principal, id, name string, policy auth.ProvisioningPolicy, from Source, m Mapping) error {
	if err := a.require(ctx, p); err != nil {
		return err
	}
	if err := a.license.Require(ctx, licensing.SAML); err != nil {
		return err
	}
	return a.Store.Create(ctx, New{ID: id, TenantID: p.TenantID, Name: name, ProvisioningPolicy: policy, Source: from, Mapping: m})
}

func (a *Admin) Update(ctx context.Context, p authz.Principal, id string, from *Source, m Mapping) (*Connection, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	if err := a.license.Require(ctx, licensing.SAML); err != nil {
		return nil, err
	}
	if err := a.Store.Update(ctx, p.TenantID, id, from, m); err != nil {
		return nil, err
	}
	return a.get(ctx, p, id)
}
