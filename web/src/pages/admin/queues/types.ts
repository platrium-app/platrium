import type { WorkerQueuesQuery } from "@/graphql/graphql"

export type QueueNode = WorkerQueuesQuery["workerQueues"][number]
