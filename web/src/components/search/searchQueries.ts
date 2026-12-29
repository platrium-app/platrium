import { graphql } from "@/graphql"

export const SEARCH = graphql(`
  query Search(
    $text: String!
    $filter: SearchFilter
    $currentFolderId: ID
    $typing: Boolean!
    $first: Int
    $after: String
  ) {
    search(
      text: $text
      filter: $filter
      currentFolderId: $currentFolderId
      typing: $typing
      first: $first
      after: $after
    ) {
      narrowed
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
          location {
            id
            name
          }
          item {
            id
            name
            type
            updatedAt
            confidentiality {
              id
              name
              description
              color
            }
            ... on File {
              mimeType
              versionId
              hasThumbnail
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
