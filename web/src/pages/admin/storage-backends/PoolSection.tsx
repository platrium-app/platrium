import type { ReactNode } from "react"

/** A part of a storage pool, under a small title. */
export function PoolSection({
  title,
  children,
}: {
  title: string
  children: ReactNode
}) {
  return (
    <section className="flex flex-col gap-2.5">
      <h3 className="text-sm text-muted-foreground">{title}</h3>
      {children}
    </section>
  )
}
