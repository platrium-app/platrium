import { Badge } from "@/components/ui/badge"
import { Spinner } from "@/components/ui/spinner"
import type { JobNode } from "./types"

/** What a job is doing, or else how its latest run went, in one word. */
export function StateBadge({ job }: { job: JobNode }) {
  if (job.waiting && job.state !== "RUNNING") {
    return <Badge variant="outline">Waiting</Badge>
  }
  return <LastRunBadge job={job} />
}

/** How the latest run of a job went, in one word. */
export function LastRunBadge({ job }: { job: JobNode }) {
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
