import { PlayIcon } from "lucide-react"
import { Button } from "@/components/ui/button"
import { formatDateTime } from "@/lib/format"
import { intervalText, shortDateText } from "./format"
import { StateBadge } from "./StateBadge"
import type { JobNode } from "./types"

const COL = {
  job: "col-span-7 min-w-0 md:col-span-4",
  group: "hidden min-w-0 xl:col-span-2 xl:block",
  runs: "hidden min-w-0 md:col-span-2 md:block",
  lastRun: "hidden min-w-0 md:col-span-2 md:block",
  actions: "col-span-5 md:col-span-4 xl:col-span-2",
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
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.job}>Background Jobs</div>
        <div className={COL.group}>Job Group</div>
        <div className={COL.runs}>Runs</div>
        <div className={COL.lastRun}>Last run</div>
        <div className={COL.actions} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {jobs.map((job) => (
          <div
            key={job.id}
            className="grid grid-cols-12 items-center gap-2 border-b px-4 py-2 text-sm text-foreground/90"
          >
            <div className={COL.job}>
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
            <div className={COL.runs}>
              <div>{intervalText(job.intervalSeconds)}</div>
              <div
                className="truncate text-xs text-muted-foreground"
                title={formatDateTime(job.nextRunAt)}
              >
                Next: {shortDateText(job.nextRunAt)}
              </div>
            </div>
            <div className={COL.lastRun}>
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
            <div className={`flex flex-wrap justify-end gap-2 ${COL.actions}`}>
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
