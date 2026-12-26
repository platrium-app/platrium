import { graphql } from "@/graphql"

export const WORKER_QUEUES = graphql(`
  query WorkerQueues {
    workerQueues {
      id
      name
      ownerKind
      ownerId
      backend
      attributes {
        name
        value
      }
      jobGroup
      createdAt
      keyFields {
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
        onlyIf {
          name
          value
        }
        isKey
      }
    }
  }
`)

/** The server tries every queue for this, which can take a while. */
export const WORKER_QUEUE_PROBLEMS = graphql(`
  query WorkerQueueProblems {
    workerQueues {
      id
      problem
    }
  }
`)

export const CHANGE_WORKER_QUEUE_KEYS = graphql(`
  mutation ChangeWorkerQueueKeys($id: ID!, $keys: [FormValueInput!]!) {
    changeWorkerQueueKeys(id: $id, keys: $keys) {
      id
    }
  }
`)
