import { graphql } from "@/graphql"

export const BACKGROUND_JOBS = graphql(`
  query BackgroundJobs {
    backgroundJobs {
      id
      description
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
  mutation RequestJob($id: ID!) {
    requestJob(id: $id) {
      id
      state
      requested
    }
  }
`)
