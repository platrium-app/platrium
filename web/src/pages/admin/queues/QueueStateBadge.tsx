import { Badge } from "@/components/ui/badge"
import { Spinner } from "@/components/ui/spinner"
import type { Checked } from "./types"

/** Whether the server can reach a queue. `checked` is undefined until that is known. */
export function QueueStateBadge({ checked }: { checked?: Checked }) {
  if (!checked) {
    return (
      <Badge variant="secondary">
        <Spinner />
        Checking
      </Badge>
    )
  }
  if (checked.problem) return <Badge variant="destructive">Unreachable</Badge>
  if (checked.warning) return <Badge variant="warning">Check settings</Badge>
  return <Badge variant="success">Connected</Badge>
}
