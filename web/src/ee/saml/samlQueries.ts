import { graphql } from "@/graphql"

export const NEW_SAML_PROVIDER = graphql(`
  query NewSamlProvider {
    newSamlProvider {
      id
      entityId
      acsUrl
    }
  }
`)

export const SAML_CONNECTION = graphql(`
  query SamlConnection($id: ID!) {
    samlConnection(providerId: $id) {
      serviceProvider {
        id
        entityId
        acsUrl
      }
      metadataUrl
      metadata {
        entityId
        signInUrl
        expiresAt
      }
      attributes {
        subject
        email
        name
      }
    }
  }
`)

export const CHECK_SAML_METADATA = graphql(`
  mutation CheckSamlMetadata($metadata: SamlMetadataInput!) {
    checkSamlMetadata(metadata: $metadata) {
      entityId
      signInUrl
      expiresAt
    }
  }
`)

export const CREATE_SAML_PROVIDER = graphql(`
  mutation CreateSamlProvider($input: CreateSamlProviderInput!) {
    createSamlProvider(input: $input)
  }
`)

export const UPDATE_SAML_CONNECTION = graphql(`
  mutation UpdateSamlConnection(
    $id: ID!
    $metadata: SamlMetadataInput
    $attributes: SamlAttributesInput!
  ) {
    updateSamlConnection(
      providerId: $id
      metadata: $metadata
      attributes: $attributes
    ) {
      metadataUrl
    }
  }
`)
