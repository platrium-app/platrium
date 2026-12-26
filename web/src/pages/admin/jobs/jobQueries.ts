import { graphql } from "@/graphql"

export const BACKGROUND_JOBS = graphql(`
  query BackgroundJobs {
    backgroundJobs {
      id
      group
      description
      args {
        name
        type
        required
        help
      }
      intervalSeconds
      nextRunAt
      state
      waiting
      startedAt
      finishedAt
      error
      result
    }
  }
`)

export const REQUEST_JOB = graphql(`
  mutation RequestJob($id: ID!, $args: Map) {
    requestJob(id: $id, args: $args) {
      id
      state
      waiting
    }
  }
`)
