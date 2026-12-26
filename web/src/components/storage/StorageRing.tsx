import { CircularProgress } from "@/components/custom/CircularProgress"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { cn } from "@/lib/utils"
import {
  readStorage,
  storageColor,
  storageText,
  type DriveStorage,
} from "./storage"

/**
 * How full a drive is: its files, and lighter its old versions. Nothing for a drive
 * without a limit.
 */
export function StorageRing({
  storage,
  className,
}: {
  storage: DriveStorage
  className?: string
}) {
  const { files, versions, limit, percent } = readStorage(storage)
  if (limit === null || percent === null) return null
  const text = storageText(storage)

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span role="img" aria-label={text} className={cn("shrink-0", className)} />
        }
      >
        <CircularProgress
          value={(files / limit) * 100}
          secondValue={(versions / limit) * 100}
          size={16}
          strokeWidth={2.25}
          ringClassName={storageColor(percent)}
        />
      </TooltipTrigger>
      <TooltipContent side="right">{text}</TooltipContent>
    </Tooltip>
  )
}
