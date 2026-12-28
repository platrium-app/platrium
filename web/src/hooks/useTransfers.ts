import { useCallback, useState } from "react"
import type { NetTransferEvent } from "platrium-sdk"
import { errorMessage } from "@/lib/errors"

/** What became of a file. */
interface Outcome {
  path: string
  status: string
  message?: string | null
}

/** The list of transfers, from the events that the SDK tells. */
export function useTransfers() {
  const [transfers, setTransfers] = useState<NetTransferEvent[]>([])
  // A transfer completes even if some of its files failed, so why they did is kept here.
  const [failures, setFailures] = useState<Record<string, string>>({})

  const follow = useCallback((event: NetTransferEvent) => {
    setTransfers((prev) =>
      prev.some((t) => t.transferId === event.transferId)
        ? prev.map((t) => (t.transferId === event.transferId ? event : t))
        : [event, ...prev]
    )
  }, [])

  const ended = (transferId: string, outcomes: Outcome[]) => {
    const failed = outcomes.filter((o) => o.status === "failed")
    failed.forEach((o) => console.error(`Failed to upload ${o.path}: ${o.message}`))
    if (failed.length === 0) return
    const why = errorMessage(failed[0].message)
    const text = outcomes.length === 1 ? why : `${failed.length} of ${outcomes.length} failed. ${why}`
    setFailures((prev) => ({ ...prev, [transferId]: text }))
  }

  const clearCompleted = () => {
    setTransfers((prev) => prev.filter((t) => t.status.type === "Preparing" || t.status.type === "Transferring"))
  }

  const shown = transfers.map((t): NetTransferEvent => {
    const message = failures[t.transferId]
    return message && t.status.type === "Completed" ? { ...t, status: { type: "Error", message } } : t
  })

  return { transfers: shown, follow, ended, clearCompleted }
}
