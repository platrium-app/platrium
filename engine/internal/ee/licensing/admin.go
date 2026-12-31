package licensing

import (
	"context"

	"platrium/internal/authz"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

// Admin is how the administrators of the server manage its license. It checks the permission
// itself.
type Admin struct {
	license *License
	users   *identity.UserStore
}

func NewAdmin(l *License, us *identity.UserStore) *Admin { return &Admin{l, us} }

func (a *Admin) require(ctx context.Context, p authz.Principal) error {
	return orchestrator.Require(ctx, a.users, p, authz.PermTenantsManage)
}

func (a *Admin) Status(ctx context.Context, p authz.Principal) (*Status, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	return a.license.Status(ctx)
}

// Available says whether features can be set up, which administrators of all tenants may know.
func (a *Admin) Available(ctx context.Context) (bool, error) {
	s, err := a.license.Status(ctx)
	return err == nil && s.Allows(), err
}

func (a *Admin) Request(ctx context.Context, p authz.Principal) (string, error) {
	if err := a.require(ctx, p); err != nil {
		return "", err
	}
	return a.license.Request(ctx)
}

func (a *Admin) Install(ctx context.Context, p authz.Principal, text string) (*Status, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	if err := a.license.Install(ctx, text); err != nil {
		return nil, err
	}
	return a.license.Status(ctx)
}
