import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { CircleAlertIcon, Layers, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ChangeKeysModal } from "@/components/modals/ChangeKeysModal"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { usePermissions } from "@/hooks/usePermissions"
import {
  CHANGE_WORKER_QUEUE_KEYS,
  WORKER_QUEUE_PROBLEMS,
  WORKER_QUEUES,
} from "./queueQueries"
import { QueueInfoDialog } from "./QueueInfoDialog"
import { QueuesTable } from "./QueuesTable"
import type { QueueNode } from "./types"

const POLL_MS = 30_000

/** The queues that the worker reads, for administrators of the native tenant. */
export default function AdminQueuesView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Queues", icon: Layers },
  ])

  const { can } = usePermissions()
  const { data, loading, error } = useQuery(WORKER_QUEUES, {
    fetchPolicy: "cache-and-network",
    pollInterval: POLL_MS,
  })
  const checked = useQuery(WORKER_QUEUE_PROBLEMS, {
    fetchPolicy: "cache-and-network",
    pollInterval: POLL_MS,
  })
  const [changeKeys] = useMutation(CHANGE_WORKER_QUEUE_KEYS, {
    refetchQueries: ["WorkerQueueProblems"],
  })
  const [dialog, setDialog] = useState<{
    kind: "info" | "keys"
    id: string
  } | null>(null)
  const close = () => setDialog(null)
  const queues = data?.workerQueues ?? []
  const chosen = queues.find((q) => q.id === dialog?.id)
  const problemOf = (queue: QueueNode) =>
    checked.data?.workerQueues.find((q) => q.id === queue.id)?.problem

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the queues"
          description={error.message}
        />
      ) : queues.length === 0 ? (
        <PlaceholderView
          icon={Layers}
          title="No queues yet"
          description="A queue shows up here once the worker or a storage backend registers one."
        />
      ) : (
        <QueuesTable
          queues={queues}
          problemOf={problemOf}
          onMoreInfo={(q) => setDialog({ kind: "info", id: q.id })}
          onChangeKeys={
            can("QUEUES_MANAGE")
              ? (q) => setDialog({ kind: "keys", id: q.id })
              : undefined
          }
        />
      )}

      {chosen && dialog?.kind === "info" && (
        <QueueInfoDialog
          queue={chosen}
          problem={problemOf(chosen)}
          onClose={close}
        />
      )}
      {chosen && dialog?.kind === "keys" && (
        <ChangeKeysModal
          of={chosen.name}
          description="They are tried before they replace the old ones. If its storage uses the same keys, change them there too."
          fields={chosen.keyFields}
          onSave={(keys) => changeKeys({ variables: { id: chosen.id, keys } })}
          onClose={close}
        />
      )}
    </div>
  )
}
