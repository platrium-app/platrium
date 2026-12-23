import { useEffect, useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { CircleAlertIcon, ListChecks, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { BACKGROUND_JOBS, REQUEST_JOB } from "./jobQueries"
import { JobsTable } from "./JobsTable"
import { LastRunDialog } from "./LastRunDialog"
import { RunJobDialog } from "./RunJobDialog"
import type { JobNode } from "./types"

const POLL_BUSY_MS = 2_000
const POLL_IDLE_MS = 15_000

/** The jobs that the worker runs, for administrators of the native tenant. */
export default function AdminJobsView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Jobs", icon: ListChecks },
  ])

  const { data, loading, error, startPolling, stopPolling } = useQuery(
    BACKGROUND_JOBS,
    { fetchPolicy: "cache-and-network" }
  )
  const [requestJob] = useMutation(REQUEST_JOB)
  const [running, setRunning] = useState<JobNode | null>(null)
  const [viewedId, setViewedId] = useState<string | null>(null)

  const jobs = data?.backgroundJobs ?? []
  const viewed = jobs.find((j) => j.id === viewedId)
  const busy = jobs.some((j) => j.requested || j.state === "RUNNING")
  useEffect(() => {
    startPolling(busy ? POLL_BUSY_MS : POLL_IDLE_MS)
    return stopPolling
  }, [busy, startPolling, stopPolling])

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <p className="max-w-xl shrink-0 pb-3 text-sm text-muted-foreground">
        Work the server does in the background. You can also run a job now. If
        it is already running, it runs once more after that.
      </p>

      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the jobs"
          description={error.message}
        />
      ) : (
        <JobsTable
          jobs={jobs}
          onRun={setRunning}
          onViewLastRun={(job) => setViewedId(job.id)}
        />
      )}

      {viewed && (
        <LastRunDialog job={viewed} onClose={() => setViewedId(null)} />
      )}

      {running && (
        <RunJobDialog
          job={running}
          onRun={(id, args) => requestJob({ variables: { id, args } })}
          onClose={() => setRunning(null)}
        />
      )}
    </div>
  )
}
