import { graphql } from "@/graphql"

export const GET_TRASH = graphql(`
  query GetTrash($driveId: ID!, $first: Int, $after: String) {
    trash(driveId: $driveId, first: $first, after: $after) {
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
          trashedAt
          purgeAfter
          item {
            id
            name
            type
            myCapabilities
            ... on File {
              size
              mimeType
            }
            ... on Folder {
              color
            }
          }
        }
      }
    }
  }
`)

export const RESTORE_ITEMS = graphql(`
  mutation RestoreItems($ids: [ID!]!) {
    restoreItems(ids: $ids) {
      id
      message
    }
  }
`)

export const DELETE_FOREVER = graphql(`
  mutation DeleteForever($ids: [ID!]!) {
    deleteForever(ids: $ids) {
      id
      message
    }
  }
`)
