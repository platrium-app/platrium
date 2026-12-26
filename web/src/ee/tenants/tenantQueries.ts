import { graphql } from "@/graphql"
import type { TenantsQuery } from "@/graphql/graphql"

export type TenantNode = TenantsQuery["tenants"][number]

export const TENANTS = graphql(`
  query Tenants {
    tenants {
      id
      alias
      name
      isNative
      createdAt
      userCount
      storageUsed
      storageLimit
    }
  }
`)

export const CREATE_TENANT = graphql(`
  mutation CreateTenant($input: CreateTenantInput!) {
    createTenant(input: $input) {
      id
    }
  }
`)

export const UPDATE_TENANT = graphql(`
  mutation UpdateTenant($id: ID!, $name: String!, $storageLimit: Int64) {
    updateTenant(id: $id, name: $name, storageLimit: $storageLimit) {
      id
      name
      storageLimit
    }
  }
`)
