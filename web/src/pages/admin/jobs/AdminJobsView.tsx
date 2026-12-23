import { useEffect, useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { CircleAlertIcon, ListChecks, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { errorMessage } from "@/lib/errors"
import { BACKGROUND_JOBS, REQUEST_JOB } from "./jobQueries"
import { JobsTable } from "./JobsTable"

const POLL_BUSY_MS = 2_000
const POLL_IDLE_MS = 15_000

/** The installation's background jobs, for administrators of the native tenant. */
export default function AdminJobsView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Background Jobs", icon: ListChecks },
  ])

  const { data, loading, error, startPolling, stopPolling } = useQuery(
    BACKGROUND_JOBS,
    { fetchPolicy: "cache-and-network" }
  )
  const [requestJob] = useMutation(REQUEST_JOB)
  const [actionError, setActionError] = useState<string | null>(null)

  const jobs = data?.backgroundJobs ?? []
  const busy = jobs.some((j) => j.requested || j.state === "RUNNING")
  useEffect(() => {
    startPolling(busy ? POLL_BUSY_MS : POLL_IDLE_MS)
    return stopPolling
  }, [busy, startPolling, stopPolling])

  const handleRun = async (id: string) => {
    setActionError(null)
    try {
      await requestJob({ variables: { id } })
    } catch (err) {
      setActionError(errorMessage(err))
    }
  }

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <p className="max-w-xl shrink-0 pb-3 text-sm text-muted-foreground">
        Work the server does by itself. Each job runs on its schedule, and you
        can run it now. If it is already running, it runs once more after that.
      </p>

      {actionError && (
        <p className="shrink-0 pb-2 text-sm font-medium text-destructive">
          {actionError}
        </p>
      )}

      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the background jobs"
          description={error.message}
        />
      ) : (
        <JobsTable jobs={jobs} onRun={handleRun} />
      )}
    </div>
  )
}
