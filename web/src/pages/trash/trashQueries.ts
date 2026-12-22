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
          }
        }
      }
    }
  }
`)

export const RESTORE_ITEM = graphql(`
  mutation RestoreItem($id: ID!) {
    restoreItem(id: $id) {
      id
      parentId
      name
      myCapabilities
    }
  }
`)

export const DELETE_FOREVER = graphql(`
  mutation DeleteForever($id: ID!) {
    deleteForever(id: $id)
  }
`)
