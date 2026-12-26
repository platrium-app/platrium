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
    }
  }
`)
