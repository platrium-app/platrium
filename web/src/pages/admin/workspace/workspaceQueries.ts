import type { ResultOf } from "@graphql-typed-document-node/core"
import { graphql } from "@/graphql"

export const WORKSPACE_APPS = graphql(`
  query WorkspaceApps {
    workspaceReady
    workspaceApps {
      id
      name
      protocol
      url
      enabled
      fileTypes {
        extension
        canEdit
      }
      fileTypesReadAt
    }
  }
`)

export type WorkspaceAppNode = ResultOf<
  typeof WORKSPACE_APPS
>["workspaceApps"][number]

export const CREATE_WORKSPACE_APP = graphql(`
  mutation CreateWorkspaceApp($input: WorkspaceAppInput!) {
    createWorkspaceApp(input: $input) {
      id
    }
  }
`)

export const UPDATE_WORKSPACE_APP = graphql(`
  mutation UpdateWorkspaceApp($id: ID!, $input: WorkspaceAppInput!) {
    updateWorkspaceApp(id: $id, input: $input) {
      id
      name
      protocol
      url
      fileTypes {
        extension
        canEdit
      }
      fileTypesReadAt
    }
  }
`)

export const SET_WORKSPACE_APP_ENABLED = graphql(`
  mutation SetWorkspaceAppEnabled($id: ID!, $enabled: Boolean!) {
    setWorkspaceAppEnabled(id: $id, enabled: $enabled) {
      id
      enabled
    }
  }
`)

export const CHECK_WORKSPACE_APP = graphql(`
  mutation CheckWorkspaceApp($id: ID!) {
    checkWorkspaceApp(id: $id) {
      id
      fileTypes {
        extension
        canEdit
      }
      fileTypesReadAt
    }
  }
`)

export const DELETE_WORKSPACE_APP = graphql(`
  mutation DeleteWorkspaceApp($id: ID!) {
    deleteWorkspaceApp(id: $id)
  }
`)
