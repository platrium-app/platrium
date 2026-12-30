import { graphql } from "@/graphql"
import type { ProvisioningQuery } from "@/graphql/graphql"

export type ProvisioningProvider =
  ProvisioningQuery["provisioning"]["providers"][number]

export const PROVISIONING = graphql(`
  query Provisioning {
    provisioning {
      url
      providers {
        id
        name
        enabled
        tokenPrefix
        tokenCreatedAt
        lastUsedAt
        userCount
        groupCount
      }
    }
  }
`)

export const CREATE_PROVISIONING_TOKEN = graphql(`
  mutation CreateProvisioningToken($providerId: ID!) {
    createProvisioningToken(providerId: $providerId) {
      token
      provider {
        id
        enabled
        tokenPrefix
        tokenCreatedAt
        lastUsedAt
      }
    }
  }
`)

export const DISABLE_PROVISIONING = graphql(`
  mutation DisableProvisioning($providerId: ID!) {
    disableProvisioning(providerId: $providerId) {
      id
      enabled
      tokenPrefix
      tokenCreatedAt
      lastUsedAt
    }
  }
`)
