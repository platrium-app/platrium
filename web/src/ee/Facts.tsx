import type { ReactNode } from "react"
import { CircleAlertIcon } from "lucide-react"

/** One line of a <dl>. */
export function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-3 items-center gap-4 px-4 py-3">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="col-span-2 min-w-0 break-words">{children}</dd>
    </div>
  )
}

/** Something that needs attention. */
export function Notice({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div
      role="alert"
      className="flex gap-3 rounded-2xl bg-destructive/10 px-4 py-3 text-sm"
    >
      <CircleAlertIcon className="mt-0.5 size-4 shrink-0 text-destructive" />
      <div className="min-w-0">
        <p className="font-medium text-destructive">{title}</p>
        <p className="break-words">{children}</p>
      </div>
    </div>
  )
}
