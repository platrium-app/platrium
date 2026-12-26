import { Badge } from "@/components/ui/badge"
import { Spinner } from "@/components/ui/spinner"
import { needsSomebody, type BackendNode } from "./types"

/** How a storage backend is doing, in a word or two. */
export function BackendStateBadge({ backend }: { backend: BackendNode }) {
  switch (backend.state) {
    case "PROVISIONING":
      return needsSomebody(backend) ? (
        <Badge variant="outline">Action required</Badge>
      ) : (
        <Badge variant="secondary">
          <Spinner />
          Provisioning
        </Badge>
      )
    case "PROVISIONING_FAILED":
      return <Badge variant="destructive">Provisioning failed</Badge>
    case "CONNECTED":
      return <Badge variant="success">Connected</Badge>
    case "UNREACHABLE":
      return <Badge variant="destructive">Unreachable</Badge>
    case "DEPROVISIONING":
      return (
        <Badge variant="secondary">
          <Spinner />
          Removing
        </Badge>
      )
    case "DEPROVISIONING_FAILED":
      return <Badge variant="destructive">Removal failed</Badge>
    case "DISABLED":
      return <Badge variant="outline">Disabled</Badge>
  }
}
