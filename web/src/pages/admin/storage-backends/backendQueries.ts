import { graphql } from "@/graphql"

export const STORAGE_BACKEND_TYPES = graphql(`
  query StorageBackendTypes {
    storageBackendTypes {
      id
      title
      description
      canSetUpByHand
      fields {
        name
        label
        help
        kind
        required
        example
        choices {
          value
          label
        }
      }
      steps {
        key
        title
        byHand
      }
    }
  }
`)

export const STORAGE_BACKENDS = graphql(`
  query StorageBackends {
    storageBackends {
      id
      name
      type
      typeTitle
      state
      problem
      takesNewFiles
      canStoreFiles
      settings {
        name
        value
      }
      secretsSet
      byHand
      steps {
        key
        title
        state
        message
        warnings
        startedAt
        endedAt
        waitsUntil
        instructions {
          text
          code
        }
        enter {
          name
          label
          help
          kind
          required
          example
          choices {
            value
            label
          }
        }
        entered {
          name
          value
        }
      }
      createdAt
    }
  }
`)

/** Says when to read them again. */
export const STORAGE_BACKENDS_CHANGED = graphql(`
  subscription StorageBackendsChanged {
    storageBackendsChanged
  }
`)

export const ADD_STORAGE_BACKEND = graphql(`
  mutation AddStorageBackend($input: AddStorageBackendInput!) {
    addStorageBackend(input: $input) {
      id
    }
  }
`)

export const RENAME_STORAGE_BACKEND = graphql(`
  mutation RenameStorageBackend($id: ID!, $name: String!) {
    renameStorageBackend(id: $id, name: $name) {
      id
      name
    }
  }
`)

export const RECONFIGURE_STORAGE_BACKEND = graphql(`
  mutation ReconfigureStorageBackend(
    $id: ID!
    $settings: [StorageValueInput!]!
    $byHand: Boolean!
  ) {
    reconfigureStorageBackend(id: $id, settings: $settings, byHand: $byHand) {
      id
    }
  }
`)

export const COMPLETE_STORAGE_STEP = graphql(`
  mutation CompleteStorageStep(
    $id: ID!
    $step: String!
    $values: [StorageValueInput!]!
  ) {
    completeStorageStep(id: $id, step: $step, values: $values) {
      id
    }
  }
`)

export const RETRY_STORAGE_BACKEND = graphql(`
  mutation RetryStorageBackend($id: ID!, $fromStep: String) {
    retryStorageBackend(id: $id, fromStep: $fromStep) {
      id
    }
  }
`)

export const SET_STORAGE_BACKEND_ENABLED = graphql(`
  mutation SetStorageBackendEnabled($id: ID!, $enabled: Boolean!) {
    setStorageBackendEnabled(id: $id, enabled: $enabled) {
      id
      state
    }
  }
`)

export const USE_STORAGE_BACKEND_FOR_NEW_FILES = graphql(`
  mutation UseStorageBackendForNewFiles($id: ID!) {
    useStorageBackendForNewFiles(id: $id) {
      id
      takesNewFiles
    }
  }
`)

export const REMOVE_STORAGE_BACKEND = graphql(`
  mutation RemoveStorageBackend($id: ID!) {
    removeStorageBackend(id: $id)
  }
`)
