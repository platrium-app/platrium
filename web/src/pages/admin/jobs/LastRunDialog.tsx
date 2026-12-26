import type { ReactNode } from "react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { cn } from "@/lib/utils"
import { formatDateTime } from "@/lib/format"
import { durationText } from "./format"
import { LastRunBadge } from "./StateBadge"
import type { JobNode } from "./types"

/** How the latest run of a job went. It follows the run while it goes on. */
export function LastRunDialog({
  job,
  onClose,
}: {
  job: JobNode
  onClose: () => void
}) {
  const message =
    job.state === "CRASHED"
      ? "The server stopped during this run. The next run does the rest."
      : (job.error ?? job.result)

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle>
            Last run of <span className="font-mono">{job.id}</span>
          </DialogTitle>
          <DialogDescription>{job.description}</DialogDescription>
        </DialogHeader>
        <div className={cn(dialogLayout.body, "pb-6")}>
          <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 gap-y-2 text-sm">
            <Detail label="Status">
              <LastRunBadge job={job} />
            </Detail>
            {job.startedAt != null && (
              <Detail label="Started">{formatDateTime(job.startedAt)}</Detail>
            )}
            {job.finishedAt != null && (
              <>
                <Detail label="Finished">
                  {formatDateTime(job.finishedAt)}
                </Detail>
                <Detail label="Took">
                  {durationText(job.startedAt, job.finishedAt)}
                </Detail>
              </>
            )}
          </dl>
          {message && (
            <p
              className={cn(
                "rounded-lg bg-muted/50 px-3 py-2 text-sm break-words whitespace-pre-wrap",
                job.state !== "SUCCEEDED" && "text-destructive"
              )}
            >
              {message}
            </p>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Detail({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd>{children}</dd>
    </>
  )
}
