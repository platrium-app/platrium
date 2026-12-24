import { graphql } from "@/graphql"

export const CREATE_TAG = graphql(`
  mutation CreateConfidentialityTag($input: ConfidentialityTagInput!) {
    createConfidentialityTag(input: $input) {
      id
      name
      description
      color
    }
  }
`)

export const UPDATE_TAG = graphql(`
  mutation UpdateConfidentialityTag($id: ID!, $input: ConfidentialityTagInput!) {
    updateConfidentialityTag(id: $id, input: $input) {
      id
      name
      description
      color
    }
  }
`)

export const ORDER_TAGS = graphql(`
  mutation OrderConfidentialityTags($ids: [ID!]!) {
    orderConfidentialityTags(ids: $ids) {
      id
    }
  }
`)

export const DELETE_TAG = graphql(`
  mutation DeleteConfidentialityTag($id: ID!) {
    deleteConfidentialityTag(id: $id)
  }
`)
