package orchestrator

import (
	"context"
	"errors"
	"fmt"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/auth"
	"platrium/internal/auth/protocol/local"
	"platrium/internal/identity"
	"platrium/internal/infra/db/ent"
)

// TenantOrchestrator orchestrates complex multi-domain operations for Tenants.
type TenantOrchestrator struct {
	tenantStore    *identity.TenantStore
	idpStore       *auth.IdpStore
	localUserStore *local.LocalUserStore
}

func NewTenantOrchestrator(
	ts *identity.TenantStore,
	is *auth.IdpStore,
	lus *local.LocalUserStore,
) *TenantOrchestrator {
	return &TenantOrchestrator{
		tenantStore:    ts,
		idpStore:       is,
		localUserStore: lus,
	}
}

// NewTenant is what it takes to set up an organization.
type NewTenant struct {
	Name          string
	Alias         string
	AdminName     string
	AdminEmail    string
	AdminPassword string
	// IsNative makes it the native tenant, of which there is only one.
	IsNative bool
}

// ProvisionNewTenant sets up a new organization: the tenant, its local identity
// provider, and its first administrator, all in one transaction. inTx opens that
// transaction, runs the function it gets, and returns its error. Usually it is
// db.WithTx; a caller that has more to save with the tenant brings its own.
func (m *TenantOrchestrator) ProvisionNewTenant(ctx context.Context, inTx func(context.Context, func(*ent.Tx) error) error, p NewTenant) (*identity.Tenant, error) {
	if len(p.Alias) < 2 {
		return nil, fmt.Errorf("%w: tenant alias must be at least 2 characters", apperr.ErrInvalid)
	}

	// The first administrator is held to the same rules as any local user.
	adminName, err := normalizeName(p.AdminName)
	if err != nil {
		return nil, err
	}
	adminEmail, err := local.NormalizeEmail(p.AdminEmail)
	if err != nil {
		return nil, err
	}
	if err := local.ValidatePassword(p.AdminPassword); err != nil {
		return nil, err
	}

	// Hash outside the transaction: bcrypt is slow and must not hold a connection.
	passwordHash, err := local.HashPassword(p.AdminPassword)
	if err != nil {
		return nil, err
	}

	tenantId, idpId, userId := nanoid.Must(), nanoid.Must(), nanoid.Must()
	var created *identity.Tenant
	err = inTx(ctx, func(tx *ent.Tx) error {
		// A. Tenant and its Local IdP
		var err error
		created, err = m.tenantStore.CreateTenantTx(ctx, tx, identity.CreateTenantParams{
			ID:       tenantId,
			Alias:    p.Alias,
			Name:     p.Name,
			IsNative: p.IsNative,
		})
		if err != nil {
			return err
		}
		if _, err := m.idpStore.CreateLocalIdpTx(ctx, tx, tenantId, idpId); err != nil {
			return err
		}

		// B. The Super Admin: a local user with a password and a personal drive.
		if _, err := m.localUserStore.CreateUserTx(ctx, tx, identity.CreateUserParams{
			ID:          userId,
			TenantID:    tenantId,
			IdpID:       idpId,
			ExternalID:  adminEmail,
			Email:       adminEmail,
			DisplayName: adminName,
			Role:        identity.RoleSuperAdmin,
		}, passwordHash); err != nil {
			return fmt.Errorf("failed to provision super admin user: %w", err)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, identity.ErrConflict) {
			// Rolled back; now it is safe to read why.
			err = fmt.Errorf("%w: %s", identity.ErrConflict, m.tenantStore.DescribeConflict(ctx, p.Alias, p.IsNative))
		}
		return nil, err
	}
	return created, nil
}
