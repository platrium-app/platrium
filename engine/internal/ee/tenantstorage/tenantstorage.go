// Package tenantstorage lets the administrators of a server choose how the files of its
// organizations are kept apart.
package tenantstorage

import (
	"context"
	"fmt"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/cluster"
	"platrium/internal/infra/db/ent/tenantstorage"
	"platrium/internal/infra/storage"
	"platrium/internal/orchestrator"
)

// Scope is between whom the same contents are stored only once.
type Scope string

const (
	ScopeTenant  Scope = "tenant"
	ScopeCluster Scope = "cluster"
)

func scopeOf(sharesChunks bool) Scope {
	if sharesChunks {
		return ScopeCluster
	}
	return ScopeTenant
}

// Admin is how administrators of the server do that. It checks the permission itself.
type Admin struct {
	db       *db.DB
	users    *identity.UserStore
	backends *storage.Backends
	license  *licensing.License
}

func NewAdmin(d *db.DB, us *identity.UserStore, b *storage.Backends, l *licensing.License) *Admin {
	return &Admin{d, us, b, l}
}

func (a *Admin) require(ctx context.Context, p authz.Principal) error {
	return orchestrator.Require(ctx, a.users, p, authz.PermStorageBackendsManage)
}

func (a *Admin) Deduplication(ctx context.Context, p authz.Principal) (Scope, error) {
	if err := a.require(ctx, p); err != nil {
		return "", err
	}
	shared, err := a.db.Cluster.Query().Where(cluster.SharesChunks(true)).Exist(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to read how files are deduplicated: %w", err)
	}
	return scopeOf(shared), nil
}

// SetDeduplication counts for what is uploaded from now on. See fsops.ChunkOwner.
func (a *Admin) SetDeduplication(ctx context.Context, p authz.Principal, to Scope) (Scope, error) {
	if err := a.require(ctx, p); err != nil {
		return "", err
	}
	shared := to == ScopeCluster
	if shared {
		if err := a.license.Require(ctx, licensing.SharedDeduplication); err != nil {
			return "", err
		}
	}
	err := a.db.WithTx(ctx, func(tx *ent.Tx) error {
		changed, err := tx.Cluster.Update().Where(cluster.SharesChunks(!shared)).SetSharesChunks(shared).Save(ctx)
		if err != nil || changed == 0 {
			return err
		}
		if shared {
			// SetTenantPool waits for the same row.
			if apart, err := tx.TenantStorage.Query().Where(tenantstorage.PoolIDNotNil()).Exist(ctx); err != nil {
				return err
			} else if apart {
				return fmt.Errorf("%w: a tenant has a storage pool of its own, so it can't share its files. Put it back in the standard pool first", apperr.ErrConflict)
			}
		}
		details := audit.Details{}
		details.Change("scope", string(scopeOf(!shared)), string(to))
		audit.InTx(ctx, tx, audit.Event{
			Action: audit.DeduplicationChanged, TenantID: audit.Native, Item: audit.Party{Type: "server"}, Details: details,
		})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to save how files are deduplicated: %w", err)
	}
	return to, nil
}
