import type { WorkerQueuesQuery } from "@/graphql/graphql"

export type QueueNode = WorkerQueuesQuery["workerQueues"][number]

/** Why a queue can't be reached: null if it can, undefined until that is known. */
export type Problem = string | null | undefined
