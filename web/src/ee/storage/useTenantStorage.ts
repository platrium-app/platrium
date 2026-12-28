import { useQuery, useSubscription } from "@apollo/client/react"
import { moveStage } from "@/pages/admin/storage-backends/types"
import { DEDUPLICATION_SCOPE } from "./deduplicationQueries"
import {
  TENANT_STORAGE,
  TENANT_STORAGE_CHANGED,
  type TenantStorageNode,
} from "./poolQueries"

/** Should the live connection be gone. */
const POLL_MS = 30_000

/** Which storage pools the tenants have. */
export const useTenantStorage = () => useQuery(TENANT_STORAGE)

/** The same, always as it is right now. A page needs this once. */
export function useFollowTenantStorage() {
  const result = useQuery(TENANT_STORAGE, {
    fetchPolicy: "cache-and-network",
    pollInterval: POLL_MS,
  })
  useSubscription(TENANT_STORAGE_CHANGED, {
    ignoreResults: true,
    onData: () => void result.refetch(),
  })
  return result
}

/** Whether tenants share stored files, so that none can have its own pool. */
export function useSharesFiles(): boolean {
  const { data } = useQuery(DEDUPLICATION_SCOPE, {
    fetchPolicy: "cache-and-network",
  })
  return data?.deduplicationScope === "CLUSTER"
}

/** What to refetch after a change. */
export const REFETCH = {
  refetchQueries: ["TenantStorage", "StorageBackends"],
  awaitRefetchQueries: true,
}

/** Whether files of a tenant are still on their way. */
export const isMoving = (t?: TenantStorageNode) =>
  t?.move != null && t.move.state !== "DONE"

/** How far that is, in a word or two, or nothing if it is over. */
export function stageOf(t?: TenantStorageNode): string | null {
  if (!t?.move) return null
  if (t.move.state === "DONE")
    return t.move.unreadable.length > 0 ? "Unreadable contents" : null
  if (t.move.state === "PAUSED") return "Paused"
  return t.move.problem ? "Failed, trying again" : moveStage(t.move)
}
