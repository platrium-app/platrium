//go:build ee

package eegraphql

import (
	"context"
	"fmt"

	"platrium/internal/apperr"
	"platrium/internal/authz"
	core "platrium/internal/graphql"
	"platrium/internal/infra/storage"
)

func mapPool(p storage.Pool, err error) (*core.StoragePool, error) {
	if err != nil {
		return nil, err
	}
	return &core.StoragePool{ID: p.ID, Name: p.Name}, nil
}

func mapTenantStorage(t storage.TenantStatus) *TenantStorage {
	return &TenantStorage{TenantID: t.TenantID, TenantName: t.TenantName, Pool: t.Pool, Move: core.MapStorageMove(t.Move)}
}

// tenantStorage returns the storage of a tenant after something was done with it.
func (r *Resolver) tenantStorage(ctx context.Context, p authz.Principal, tenantID string, err error) (*TenantStorage, error) {
	if err != nil {
		return nil, err
	}
	all, err := r.TenantStorageAdmin.Tenants(ctx, p)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		if t.TenantID == tenantID {
			return mapTenantStorage(t), nil
		}
	}
	return nil, fmt.Errorf("%w: tenant", apperr.ErrNotFound)
}
