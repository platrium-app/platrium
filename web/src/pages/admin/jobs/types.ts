import type { BackgroundJobsQuery } from "@/graphql/graphql"

export type JobNode = BackgroundJobsQuery["backgroundJobs"][number]
export type JobArgNode = JobNode["args"][number]
