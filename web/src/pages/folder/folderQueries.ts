import { graphql } from "@/graphql"

/** A folder or file, and the folders it is in. */
export const GET_FOLDER_INFO = graphql(`
  query GetFolderInfo($id: ID!) {
    item(id: $id) {
      id
      parentId
      name
      type
      myCapabilities
      confidentiality {
        id
        name
        description
        color
      }
      ownConfidentiality {
        id
      }
      path {
        id
        name
      }
    }
  }
`)

export const GET_FOLDER_CONTENTS = graphql(`
  query GetFolderContents(
    $folderId: ID!
    $sort: ItemSort
    $first: Int
    $after: String
  ) {
    folderContents(
      folderId: $folderId
      sort: $sort
      first: $first
      after: $after
    ) {
      totalCount
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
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
  }
`)

export const FOLDER_PAGE_SIZE = 100
