import { Badge } from "@/components/ui/badge"
import { Spinner } from "@/components/ui/spinner"
import { cn } from "@/lib/utils"

/** Shows that the storage is still taking in a file that was just uploaded. */
export function ProcessingBadge({
  item,
  className,
}: {
  item: { processing?: boolean }
  className?: string
}) {
  if (!item.processing) return null
  return (
    <Badge
      variant="secondary"
      title="It was just uploaded. It can be opened in a moment."
      className={cn("shrink-0", className)}
    >
      <Spinner />
      Processing
    </Badge>
  )
}
