import type { WorkerQueuesQuery } from "@/graphql/graphql"

export type QueueNode = WorkerQueuesQuery["workerQueues"][number]

/** What the server finds when it tries a queue. */
export interface Checked {
  /** Why it can't be reached. */
  problem?: string | null
  /** How its backend should be set up instead. */
  warning?: string | null
}
