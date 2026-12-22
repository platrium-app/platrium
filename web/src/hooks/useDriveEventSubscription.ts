import { graphql } from "@/graphql"
import { useSubscription, useApolloClient } from "@apollo/client/react"

const DRIVE_ITEM_CHANGED_SUB = graphql(`
  subscription DriveItemChanged {
    driveItemChanged {
      eventType
      itemId
      deletedIds
    }
  }
`)

/** Pass enabled = false for visitors who are not signed in: they have no one to receive events for. */
export function useDriveEventSubscription(onUpdateNeeded: () => void, enabled = true) {
  const client = useApolloClient()

  useSubscription(DRIVE_ITEM_CHANGED_SUB, {
    skip: !enabled,
    onData: ({ data }) => {
      const event = data.data?.driveItemChanged
      if (!event) return

      if (event.eventType === "DELETED") {
        // Surgically remove them from Apollo's normalized cache.
        // We evict both File and Folder typenames since we don't know which each is.
        for (const id of event.deletedIds) {
          client.cache.evict({ id: `File:${id}` })
          client.cache.evict({ id: `Folder:${id}` })
        }
        client.cache.gc()
        // Counts, and the trash they may have gone into, still have to be read again.
        onUpdateNeeded()
      } else if (event.eventType === "UPDATED" && event.itemId) {
        // An item was created, renamed, or moved.
        // The safest way to handle connections (paginated lists) is to refetch.
        // Apollo will merge the refetched list seamlessly without jumping the scroll position.
        onUpdateNeeded()
      }
    },
  })
}
