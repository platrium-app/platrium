import { HardDriveDownload } from "lucide-react"
import { cn } from "@/lib/utils"

/** Says that an item is on this computer, also without a connection. */
export function KeptMark({ className }: { className?: string }) {
  return (
    <HardDriveDownload
      aria-label="Kept offline"
      className={cn("size-3.5 shrink-0 text-muted-foreground", className)}
    />
  )
}
