import type * as React from "react"
import { Spinner } from "@/components/ui/spinner"
import { cn } from "@/lib/utils"

/**
 * Says that the storage is still taking in a file that was just uploaded, in place of
 * what is usually there.
 */
export function ProcessingText({
  item,
  className,
  children,
}: {
  item: { processing?: boolean }
  className?: string
  children?: React.ReactNode
}) {
  if (!item.processing) return children
  return (
    <span
      title="It was just uploaded. It can be opened in a moment."
      className={cn("inline-flex items-center gap-1.5 font-sans", className)}
    >
      <Spinner className="size-3" />
      Processing
    </span>
  )
}
