import { useQuery } from "@apollo/client/react"
import { GET_DRIVES } from "./driveQueries"

/** The drives of the user. They are loaded once, however many places show them. */
export function useDrives() {
  const { data, loading, error } = useQuery(GET_DRIVES)
  const drives = data?.drives ?? []
  const ofType = (type: string) =>
    drives.filter((d) => d.driveMetadata?.driveType === type)
  return {
    drives,
    privateDrives: ofType("PRIVATE"),
    sharedDrives: ofType("SHARED"),
    loading,
    error,
  }
}
