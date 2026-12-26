import { PlayIcon } from "lucide-react"
import { Button } from "@/components/ui/button"
import { formatDateTime } from "@/lib/format"
import { intervalText, shortDateText } from "./format"
import { StateBadge } from "./StateBadge"
import type { JobNode } from "./types"

// The last column has room for both buttons next to each other, except on a phone.
const ROW =
  "grid grid-cols-[minmax(0,1fr)_8rem] gap-2 border-b px-4 text-sm md:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,1fr)_15rem] xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_15rem]"

const COL = {
  group: "hidden min-w-0 xl:block",
  other: "hidden min-w-0 md:block",
}

/** Every job: what starts it, how its latest run went, and a button to run it now. */
export function JobsTable({
  jobs,
  onRun,
  onViewLastRun,
}: {
  jobs: JobNode[]
  onRun: (job: JobNode) => void
  onViewLastRun: (job: JobNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div
        className={`${ROW} py-3 font-medium text-muted-foreground select-none`}
      >
        <div>Background Jobs</div>
        <div className={COL.group}>Job Group</div>
        <div className={COL.other}>Runs</div>
        <div className={COL.other}>Last run</div>
      </div>
      <div className="w-full flex-1 overflow-auto">
        {jobs.map((job) => (
          <div
            key={job.id}
            className={`${ROW} items-center py-2 text-foreground/90`}
          >
            <div className="min-w-0">
              <div className="truncate font-mono font-medium">{job.id}</div>
              <div
                className="truncate text-xs text-muted-foreground"
                title={job.description}
              >
                {job.description}
              </div>
              <div className="pt-1 md:hidden">
                <StateBadge job={job} />
              </div>
            </div>
            <div className={COL.group}>
              <div className="truncate font-mono" title={job.group}>
                {job.group}
              </div>
            </div>
            <div className={COL.other}>
              <div>{intervalText(job.intervalSeconds)}</div>
              <div
                className="truncate text-xs text-muted-foreground"
                title={formatDateTime(job.nextRunAt)}
              >
                Next: {shortDateText(job.nextRunAt)}
              </div>
            </div>
            <div className={COL.other}>
              <StateBadge job={job} />
              {job.startedAt != null && (
                <div
                  className="truncate pt-0.5 text-xs text-muted-foreground"
                  title={formatDateTime(job.startedAt)}
                >
                  {shortDateText(job.startedAt)}
                </div>
              )}
            </div>
            <div className="flex flex-wrap items-center justify-end gap-1">
              {job.startedAt != null && (
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => onViewLastRun(job)}
                  aria-label={`View the last run of ${job.id}`}
                >
                  View last run
                </Button>
              )}
              <Button
                variant="outline"
                size="sm"
                onClick={() => onRun(job)}
                aria-label={`Run ${job.id} now`}
              >
                <PlayIcon />
                Run now
              </Button>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
