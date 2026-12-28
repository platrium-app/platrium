import type { ReactNode } from "react"

/** A part of a storage pool, under a small title. */
export function PoolSection({
  title,
  action,
  children,
}: {
  title: string
  /** A button across from the title. */
  action?: ReactNode
  children: ReactNode
}) {
  return (
    <section className="flex flex-col gap-2.5">
      <div className="flex min-h-6 items-center justify-between gap-2">
        <h3 className="text-sm text-muted-foreground">{title}</h3>
        {action}
      </div>
      {children}
    </section>
  )
}
