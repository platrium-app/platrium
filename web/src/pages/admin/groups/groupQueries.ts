import type { ResultOf } from "@graphql-typed-document-node/core"
import { graphql } from "@/graphql"

export const ADMIN_GROUPS = graphql(`
  query AdminGroups($first: Int, $after: String, $search: String) {
    adminGroups(first: $first, after: $after, search: $search) {
      totalCount
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
          id
          name
          createdAt
          userCount
          editable
          source {
            id
            name
            type
            isLocal
          }
        }
      }
    }
  }
`)

export const GROUP_MEMBERS = graphql(`
  query GroupMembers($groupId: ID!, $first: Int, $after: String) {
    adminGroups(groupId: $groupId, first: 200) {
      edges {
        cursor
        node {
          id
          name
          userCount
        }
      }
    }
    adminUsers(groupId: $groupId, first: $first, after: $after) {
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        cursor
        node {
          id
          email
          displayName
          disabled
        }
      }
    }
  }
`)

export const CREATE_GROUP = graphql(`
  mutation CreateGroup($name: String!) {
    createGroup(name: $name) {
      id
      name
      createdAt
      userCount
      editable
      source {
        id
        name
        type
        isLocal
      }
    }
  }
`)

export const RENAME_GROUP = graphql(`
  mutation RenameGroup($id: ID!, $name: String!) {
    renameGroup(id: $id, name: $name) {
      id
      name
    }
  }
`)

export const DELETE_GROUP = graphql(`
  mutation DeleteGroup($id: ID!) {
    deleteGroup(id: $id)
  }
`)

export const ADD_GROUP_MEMBERS = graphql(`
  mutation AddGroupMembers($id: ID!, $members: GroupMembersInput!) {
    addGroupMembers(id: $id, members: $members) {
      id
      userCount
    }
  }
`)

export const REMOVE_GROUP_MEMBERS = graphql(`
  mutation RemoveGroupMembers($id: ID!, $members: GroupMembersInput!) {
    removeGroupMembers(id: $id, members: $members) {
      id
      userCount
    }
  }
`)

export type AdminGroupNode = ResultOf<
  typeof ADMIN_GROUPS
>["adminGroups"]["edges"][number]["node"]
