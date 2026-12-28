import type { ReactNode } from "react"
import { InfoIcon } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover"

/** An "i" that explains something to those who point at it or click it. */
export function InfoPopover({
  title,
  children,
}: {
  title: string
  children: ReactNode
}) {
  return (
    <Popover>
      <PopoverTrigger
        openOnHover
        delay={150}
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="-my-1 size-6 text-muted-foreground"
            aria-label={`Info: ${title}`}
          />
        }
      >
        <InfoIcon className="size-4" />
      </PopoverTrigger>
      <PopoverContent align="start" className="w-80 gap-2">
        <PopoverTitle>{title}</PopoverTitle>
        <div className="break-words whitespace-pre-line text-muted-foreground">
          {children}
        </div>
      </PopoverContent>
    </Popover>
  )
}

/** Several facts in an InfoPopover, one below the other. */
export function InfoList({ facts }: { facts: string[] }) {
  return (
    <ul className="flex list-disc flex-col gap-1.5 pl-4">
      {facts.map((fact) => (
        <li key={fact}>{fact}</li>
      ))}
    </ul>
  )
}
