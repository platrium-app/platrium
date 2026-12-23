import { CircleAlertIcon, Clock, PlayIcon } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import type { BackgroundJobsQuery } from "@/graphql/graphql"

type JobNode = BackgroundJobsQuery["backgroundJobs"][number]

const COL = {
  job: "col-span-8 md:col-span-5",
  schedule: "hidden md:col-span-2 md:block",
  lastRun: "hidden md:col-span-3 md:block",
  run: "col-span-4 md:col-span-2",
}

/** Dates arrive as ISO strings; the generated types don't say so. */
function dateText(value: unknown): string {
  return new Date(String(value)).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  })
}

function scheduleText(seconds: number): string {
  const units = [
    ["day", 86_400],
    ["hour", 3_600],
    ["minute", 60],
  ] as const
  for (const [unit, size] of units) {
    if (seconds % size === 0) {
      const n = seconds / size
      return n === 1 ? `Every ${unit}` : `Every ${n} ${unit}s`
    }
  }
  return `Every ${seconds} seconds`
}

function StateBadge({ job }: { job: JobNode }) {
  switch (job.state) {
    case "RUNNING":
      return (
        <Badge variant="secondary">
          <Spinner />
          Running
        </Badge>
      )
    case "SUCCEEDED":
      return <Badge variant="secondary">Succeeded</Badge>
    case "FAILED":
      return <Badge variant="destructive">Failed</Badge>
    case "CRASHED":
      return <Badge variant="destructive">Interrupted</Badge>
    default:
      return <Badge variant="outline">Never ran</Badge>
  }
}

/** Every job with its latest run, and a button to run it now. */
export function JobsTable({
  jobs,
  onRun,
}: {
  jobs: JobNode[]
  onRun: (id: string) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.job}>Job</div>
        <div className={COL.schedule}>Schedule</div>
        <div className={COL.lastRun}>Last run</div>
        <div className={COL.run} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {jobs.map((job) => (
          <div
            key={job.id}
            className="grid grid-cols-12 items-start gap-x-2 gap-y-3 border-b px-4 py-3 text-sm text-foreground/90"
          >
            <div className={COL.job}>
              <div className="font-mono font-medium break-all">{job.id}</div>
              <div className="text-xs text-muted-foreground">
                {job.description}
              </div>
            </div>
            <div className={COL.schedule}>
              <div>{scheduleText(job.intervalSeconds)}</div>
              <div className="text-xs text-muted-foreground">
                Next: {dateText(job.nextRunAt)}
              </div>
            </div>
            <div className={COL.lastRun}>
              <StateBadge job={job} />
              {job.startedAt != null && (
                <div className="pt-1 text-xs text-muted-foreground">
                  {dateText(job.startedAt)}
                </div>
              )}
            </div>
            <div className={`flex justify-end ${COL.run}`}>
              <Button
                variant="outline"
                size="sm"
                disabled={job.requested}
                onClick={() => onRun(job.id)}
                aria-label={`Run ${job.id} now`}
              >
                {job.requested ? <Clock /> : <PlayIcon />}
                {!job.requested
                  ? "Run now"
                  : job.state === "RUNNING"
                    ? "Runs again next"
                    : "Starting…"}
              </Button>
            </div>
            {job.state === "CRASHED" && (
              <JobMessage error>
                The server stopped during this run. The next run does the rest.
              </JobMessage>
            )}
            {job.error && <JobMessage error>{job.error}</JobMessage>}
            {job.result && <JobMessage>{job.result}</JobMessage>}
          </div>
        ))}
      </div>
    </div>
  )
}

function JobMessage({
  error,
  children,
}: {
  error?: boolean
  children: React.ReactNode
}) {
  return (
    <div className="col-span-12 flex gap-2 rounded-lg bg-muted/50 px-3 py-2 text-xs">
      {error && <CircleAlertIcon className="size-4 shrink-0 text-destructive" />}
      <span className="min-w-0 break-words whitespace-pre-wrap">
        {children}
      </span>
    </div>
  )
}
