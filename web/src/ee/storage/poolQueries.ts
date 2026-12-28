import { graphql } from "@/graphql"
import type { TenantStorageQuery } from "@/graphql/graphql"

export type TenantStorageNode = TenantStorageQuery["tenantStorage"][number]

export const TENANT_STORAGE = graphql(`
  query TenantStorage {
    storagePools {
      id
      name
    }
    tenantStorage {
      tenantId
      tenantName
      pool
      move {
        to
        state
        progress
        waitsUntil
        size
        unreadable
        problem
        retryAt
        startedAt
      }
    }
  }
`)

export const TENANT_NAMES = graphql(`
  query TenantNames {
    tenants {
      id
      name
    }
  }
`)

/** Says when to read it again. */
export const TENANT_STORAGE_CHANGED = graphql(`
  subscription TenantStorageChanged {
    storageBackendsChanged
  }
`)

export const ADD_STORAGE_POOL = graphql(`
  mutation AddStoragePool($name: String!) {
    addStoragePool(name: $name) {
      id
    }
  }
`)

export const RENAME_STORAGE_POOL = graphql(`
  mutation RenameStoragePool($id: ID!, $name: String!) {
    renameStoragePool(id: $id, name: $name) {
      id
      name
    }
  }
`)

export const REMOVE_STORAGE_POOL = graphql(`
  mutation RemoveStoragePool($id: ID!) {
    removeStoragePool(id: $id)
  }
`)

export const SET_STORAGE_BACKEND_POOL = graphql(`
  mutation SetStorageBackendPool($id: ID!, $pool: ID!) {
    setStorageBackendPool(id: $id, pool: $pool) {
      id
    }
  }
`)

export const SET_TENANT_STORAGE_POOL = graphql(`
  mutation SetTenantStoragePool($tenantId: ID!, $pool: ID!) {
    setTenantStoragePool(tenantId: $tenantId, pool: $pool) {
      tenantId
    }
  }
`)

export const PAUSE_TENANT_STORAGE_MOVE = graphql(`
  mutation PauseTenantStorageMove($tenantId: ID!) {
    pauseTenantStorageMove(tenantId: $tenantId) {
      tenantId
    }
  }
`)

export const RESUME_TENANT_STORAGE_MOVE = graphql(`
  mutation ResumeTenantStorageMove($tenantId: ID!) {
    resumeTenantStorageMove(tenantId: $tenantId) {
      tenantId
    }
  }
`)
