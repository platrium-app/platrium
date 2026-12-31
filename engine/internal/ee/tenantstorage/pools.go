package tenantstorage

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/ent/tenantstorage"
	"platrium/internal/infra/storage"
)

const maxPoolName = 100

// change is require for what needs the feature in the license.
func (a *Admin) change(ctx context.Context, p authz.Principal) error {
	if err := a.require(ctx, p); err != nil {
		return err
	}
	return a.license.Require(ctx, licensing.StoragePools)
}

func poolName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxPoolName || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: a pool needs a name with up to %d characters", apperr.ErrInvalid, maxPoolName)
	}
	return name, nil
}

func poolEvent(action audit.Action, r *ent.StoragePool) audit.Event {
	return audit.Event{
		Action: action, TenantID: audit.Native, Item: audit.Party{Type: "storage_pool", ID: r.ID, Name: r.Name}, Details: audit.Details{},
	}
}

func pool(ctx context.Context, tx *ent.Tx, id string) (*ent.StoragePool, error) {
	r, err := tx.StoragePool.Get(ctx, id)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: storage pool %q", apperr.ErrNotFound, id)
	}
	return r, err
}

// AddPool adds an empty pool.
func (a *Admin) AddPool(ctx context.Context, p authz.Principal, name string) (out storage.Pool, err error) {
	if err := a.change(ctx, p); err != nil {
		return out, err
	}
	if name, err = poolName(name); err != nil {
		return out, err
	}
	err = a.db.WithTx(ctx, func(tx *ent.Tx) error {
		r, err := tx.StoragePool.Create().SetName(name).Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save a storage pool: %w", err)
		}
		out = storage.NewPool(r)
		audit.InTx(ctx, tx, poolEvent(audit.StoragePoolAdded, r))
		return nil
	})
	a.changed(err)
	return out, err
}

// RenamePool changes the name of a pool. The default one has none.
func (a *Admin) RenamePool(ctx context.Context, p authz.Principal, id, name string) (out storage.Pool, err error) {
	if err := a.change(ctx, p); err != nil {
		return out, err
	}
	if name, err = poolName(name); err != nil {
		return out, err
	}
	err = a.db.WithTx(ctx, func(tx *ent.Tx) error {
		r, err := pool(ctx, tx, id)
		if err != nil {
			return err
		}
		out = storage.NewPool(r)
		if r.Name == name {
			return nil
		}
		out.Name = name
		e := poolEvent(audit.StoragePoolRenamed, r)
		e.Details.Change("name", r.Name, name)
		audit.InTx(ctx, tx, e)
		return tx.StoragePool.UpdateOneID(id).SetName(name).Exec(ctx)
	})
	a.changed(err)
	return out, err
}

// RemovePool removes a pool that nothing is in.
func (a *Admin) RemovePool(ctx context.Context, p authz.Principal, id string) error {
	if err := a.require(ctx, p); err != nil {
		return err
	}
	err := a.db.WithTx(ctx, func(tx *ent.Tx) error {
		r, err := pool(ctx, tx, id)
		if err != nil {
			return err
		}
		if any, err := tx.StorageBackend.Query().Where(storagebackend.PoolID(id)).Exist(ctx); err != nil {
			return err
		} else if any {
			return fmt.Errorf("%w: there is still storage in the pool", apperr.ErrConflict)
		}
		if any, err := tx.TenantStorage.Query().Where(tenantstorage.PoolID(id)).Exist(ctx); err != nil {
			return err
		} else if any {
			return fmt.Errorf("%w: tenants still use the pool", apperr.ErrConflict)
		}
		audit.InTx(ctx, tx, poolEvent(audit.StoragePoolRemoved, r))
		return tx.StoragePool.DeleteOne(r).Exec(ctx)
	})
	if ent.IsConstraintError(err) {
		err = fmt.Errorf("%w: somebody just started to use the pool", apperr.ErrConflict)
	}
	a.changed(err)
	return err
}

func (a *Admin) changed(err error) {
	if err == nil {
		a.backends.Changed()
	}
}

// SetBackendPool puts a backend that has no files in another pool.
func (a *Admin) SetBackendPool(ctx context.Context, p authz.Principal, id, pool string) error {
	if err := a.change(ctx, p); err != nil {
		return err
	}
	return a.backends.SetPool(ctx, id, pool)
}

// Tenants returns the tenants that have or had a pool of their own.
func (a *Admin) Tenants(ctx context.Context, p authz.Principal) ([]storage.TenantStatus, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	return a.backends.Tenants(ctx)
}

// SetTenantPool makes a tenant use a pool, and starts to move its files there.
func (a *Admin) SetTenantPool(ctx context.Context, p authz.Principal, tenantID, id string) error {
	apart := id != storage.DefaultPool
	check := a.require // anybody may go back
	if apart {
		check = a.change
	}
	if err := check(ctx, p); err != nil {
		return err
	}
	err := a.db.WithTx(ctx, func(tx *ent.Tx) error {
		// SetDeduplication changes this row, so only one of the two happens.
		q := tx.Cluster.Query()
		if a.db.RowLocks() {
			q = q.ForUpdate()
		}
		all, err := q.All(ctx)
		if err != nil {
			return err
		}
		if apart && len(all) > 0 && all[0].SharesChunks {
			return fmt.Errorf("%w: tenants share stored files. Set deduplication to within each tenant first", apperr.ErrConflict)
		}
		t, err := tx.Tenant.Get(ctx, tenantID)
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: tenant", apperr.ErrNotFound)
		}
		if err != nil {
			return err
		}
		e := audit.Event{
			Action: audit.TenantPoolSet, TenantID: audit.Native, Item: audit.Party{Type: "organization", ID: t.ID, Name: t.Name}, Details: audit.Details{"pool": id},
		}
		if apart {
			to, err := pool(ctx, tx, id)
			if err != nil {
				return err
			}
			e.Details["pool_name"] = to.Name
		}
		if err := a.backends.SetTenantPool(ctx, tx, tenantID, id); err != nil {
			return err
		}
		audit.InTx(ctx, tx, e)
		return nil
	})
	if err == nil {
		a.backends.TenantPoolSet(ctx, tenantID)
	}
	return err
}

// PauseTenantMove and ResumeTenantMove are like those of a backend.
func (a *Admin) PauseTenantMove(ctx context.Context, p authz.Principal, tenantID string) error {
	if err := a.require(ctx, p); err != nil {
		return err
	}
	return a.backends.PauseMove(ctx, storage.MoveArgs{Tenant: tenantID})
}

func (a *Admin) ResumeTenantMove(ctx context.Context, p authz.Principal, tenantID string) error {
	if err := a.require(ctx, p); err != nil {
		return err
	}
	return a.backends.ResumeMove(ctx, storage.MoveArgs{Tenant: tenantID})
}
