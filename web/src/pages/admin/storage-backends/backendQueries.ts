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
        info
        kind
        required
        example
        choices {
          value
          label
        }
        onlyIf {
          name
          value
        }
        isKey
      }
      before {
        text
        code
        for
      }
      beforeByHand {
        text
        code
        for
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
    storagePools {
      id
      name
      strategy
    }
    storageBackends {
      id
      pool
      name
      type
      typeTitle
      state
      problem
      settings {
        name
        value
      }
      secretsSet
      byHand
      webhook {
        url
        tokenCreatedAt
        replacing
      }
      steps {
        key
        title
        webhook
        state
        message
        warnings
        startedAt
        endedAt
        waitsUntil
        instructions {
          text
          code
          for
        }
        enter {
          name
          label
          help
          info
          kind
          required
          example
          choices {
            value
            label
          }
          onlyIf {
            name
            value
          }
          isKey
        }
        entered {
          name
          value
        }
      }
      teardown {
        key
        title
        webhook
        state
        message
        warnings
        startedAt
        endedAt
        waitsUntil
        instructions {
          text
          code
          for
        }
        enter {
          name
          label
          help
          info
          kind
          required
          example
          choices {
            value
            label
          }
          onlyIf {
            name
            value
          }
          isKey
        }
        entered {
          name
          value
        }
      }
      leaves
      stays
      move {
        to
        state
        progress
        waitsUntil
        size
        unreadable
        problem
        retryAt
        startedAt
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
    $settings: [FormValueInput!]!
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
    $values: [FormValueInput!]!
  ) {
    completeStorageStep(id: $id, step: $step, values: $values) {
      id
    }
  }
`)

export const CHANGE_STORAGE_BACKEND_KEYS = graphql(`
  mutation ChangeStorageBackendKeys($id: ID!, $keys: [FormValueInput!]!) {
    changeStorageBackendKeys(id: $id, keys: $keys) {
      id
    }
  }
`)

export const CREATE_STORAGE_WEBHOOK_TOKEN = graphql(`
  mutation CreateStorageWebhookToken($id: ID!) {
    createStorageWebhookToken(id: $id)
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

export const MOVE_STORAGE_BACKEND_FILES = graphql(`
  mutation MoveStorageBackendFiles($id: ID!, $to: ID!) {
    moveStorageBackendFiles(id: $id, to: $to) {
      id
    }
  }
`)

export const PAUSE_STORAGE_MOVE = graphql(`
  mutation PauseStorageMove($id: ID!) {
    pauseStorageMove(id: $id) {
      id
    }
  }
`)

export const RESUME_STORAGE_MOVE = graphql(`
  mutation ResumeStorageMove($id: ID!) {
    resumeStorageMove(id: $id) {
      id
    }
  }
`)

export const STOP_STORAGE_MOVE = graphql(`
  mutation StopStorageMove($id: ID!) {
    stopStorageMove(id: $id) {
      id
    }
  }
`)

export const SET_STORAGE_POOL_STRATEGY = graphql(`
  mutation SetStoragePoolStrategy($id: ID!, $strategy: StorageStrategy!) {
    setStoragePoolStrategy(id: $id, strategy: $strategy) {
      id
      strategy
    }
  }
`)

export const REMOVE_STORAGE_BACKEND = graphql(`
  mutation RemoveStorageBackend($id: ID!) {
    removeStorageBackend(id: $id)
  }
`)

export const REMOVE_STORAGE_BACKEND_ANYWAY = graphql(`
  mutation RemoveStorageBackendAnyway($id: ID!) {
    removeStorageBackendAnyway(id: $id)
  }
`)
