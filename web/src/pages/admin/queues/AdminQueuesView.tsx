import { useState } from "react"
import { useQuery } from "@apollo/client/react"
import { CircleAlertIcon, Layers, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { WORKER_QUEUES } from "./queueQueries"
import { QueueInfoDialog } from "./QueueInfoDialog"
import { QueuesTable } from "./QueuesTable"

const POLL_MS = 30_000

/** The queues that the worker reads, for administrators of the native tenant. Nothing can be changed here. */
export default function AdminQueuesView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Queues", icon: Layers },
  ])

  const { data, loading, error } = useQuery(WORKER_QUEUES, {
    fetchPolicy: "cache-and-network",
    pollInterval: POLL_MS,
  })
  const [viewedId, setViewedId] = useState<string | null>(null)
  const queues = data?.workerQueues ?? []
  const viewed = queues.find((q) => q.id === viewedId)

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
        <QueuesTable queues={queues} onMoreInfo={(q) => setViewedId(q.id)} />
      )}

      {viewed && (
        <QueueInfoDialog queue={viewed} onClose={() => setViewedId(null)} />
      )}
    </div>
  )
}
