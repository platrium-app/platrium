import { useQuery, useSubscription } from "@apollo/client/react"
import { STORAGE_BACKENDS, STORAGE_BACKENDS_CHANGED } from "./backendQueries"

/** Should the live connection be gone. */
const POLL_MS = 30_000

/** All storage backends, always as they are right now. */
export function useStorageBackends() {
  const result = useQuery(STORAGE_BACKENDS, {
    fetchPolicy: "cache-and-network",
    pollInterval: POLL_MS,
  })
  useSubscription(STORAGE_BACKENDS_CHANGED, {
    ignoreResults: true,
    onData: () => void result.refetch(),
  })
  return result
}
