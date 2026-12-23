import { graphql } from "@/graphql"

export const BACKGROUND_JOBS = graphql(`
  query BackgroundJobs {
    backgroundJobs {
      id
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
      requested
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
      requested
    }
  }
`)
