import { useEffect, useRef } from "react"
import { useApolloClient, useQuery } from "@apollo/client/react"
import { useLiveUpdates } from "@/contexts/LiveUpdatesContext"
import { GET_DRIVES } from "./driveQueries"

/** The drives of the user. They are loaded once, however many places show them. */
export function useDrives() {
  const query = useQuery(GET_DRIVES)
  // While they are read again, the ones from before stay on the screen.
  const data = query.data ?? query.previousData
  const drives = data?.drives ?? []
  const ofType = (type: string) =>
    drives.filter((d) => d.driveMetadata?.driveType === type)
  return {
    drives,
    privateDrives: ofType("PRIVATE"),
    sharedDrives: ofType("SHARED"),
    loading: !data && query.loading,
    error: data ? undefined : query.error,
  }
}

/** Several changes that come together are read once. */
const SETTLE_MS = 500

/** Reads again what the drives hold whenever something in them changed. For one place only. */
export function useStorageUpdates() {
  const client = useApolloClient()
  const timer = useRef<number>(undefined)
  useLiveUpdates(() => {
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => void client.refetchQueries({ include: [GET_DRIVES] }), SETTLE_MS)
  })
  useEffect(() => () => window.clearTimeout(timer.current), [])
}
