import { graphql } from "@/graphql"

export const RECENT_FILES = graphql(`
  query RecentFiles($first: Int, $after: String) {
    recentFiles(first: $first, after: $after) {
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
          at
          edited
          file {
            id
            parentId
            name
            type
            size
            mimeType
            processing
            versionId
            hasThumbnail
            myCapabilities
            createdAt
            updatedAt
            confidentiality {
              id
              name
              description
              color
            }
            ownConfidentiality {
              id
            }
          }
        }
      }
    }
  }
`)

export const RECENTLY_SHARED = graphql(`
  query RecentlyShared($first: Int) {
    recentlyShared(first: $first) {
      role
      sharedAt
      item {
        id
        parentId
        name
        type
        myCapabilities
        createdAt
        updatedAt
        confidentiality {
          id
          name
          description
          color
        }
        ownConfidentiality {
          id
        }
        ... on File {
          size
          mimeType
          processing
          versionId
          hasThumbnail
        }
        ... on Folder {
          color
        }
      }
    }
  }
`)

export const NOTE_OPENED = graphql(`
  mutation NoteOpened($fileId: ID!) {
    noteOpened(fileId: $fileId)
  }
`)
