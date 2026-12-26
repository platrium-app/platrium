import { Badge } from "@/components/ui/badge"
import { Spinner } from "@/components/ui/spinner"
import type { Problem } from "./types"

/** Whether the server can reach a queue. */
export function QueueStateBadge({ problem }: { problem: Problem }) {
  if (problem === undefined) {
    return (
      <Badge variant="secondary">
        <Spinner />
        Checking
      </Badge>
    )
  }
  return problem === null ? (
    <Badge variant="success">Connected</Badge>
  ) : (
    <Badge variant="destructive">Unreachable</Badge>
  )
}
