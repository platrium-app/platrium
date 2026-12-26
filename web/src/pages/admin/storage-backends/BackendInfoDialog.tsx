import type { ReactNode } from "react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { formatDateTime } from "@/lib/format"
import { cn } from "@/lib/utils"
import { BackendStateBadge } from "./BackendStateBadge"
import { Warnings } from "./SetupSteps"
import type { BackendNode, BackendType } from "./types"

/** Everything about a storage backend that was set up. */
export function BackendInfoDialog({
  backend,
  type,
  onClose,
}: {
  backend: BackendNode
  /** Undefined for one that comes with the server. */
  type?: BackendType
  onClose: () => void
}) {
  const field = (name: string) => type?.fields.find((f) => f.name === name)
  const warnings = backend.steps.flatMap((s) => s.warnings)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">{backend.name}</DialogTitle>
          <DialogDescription>
            {backend.typeTitle}, added {formatDateTime(backend.createdAt)}
          </DialogDescription>
        </DialogHeader>
        <div className={cn(dialogLayout.body, "pb-6")}>
          {backend.problem && (
            <p className="text-sm font-medium break-words text-destructive">
              {backend.problem}
            </p>
          )}
          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
            <Detail label="Status">
              <BackendStateBadge backend={backend} />
            </Detail>
            <Detail label="New files">
              {backend.takesNewFiles ? "Go here" : "Go somewhere else"}
            </Detail>
            <Detail label="ID">
              <span className="font-mono">{backend.id}</span>
            </Detail>
            {backend.settings.map(({ name, value }) => (
              <Detail key={name} label={field(name)?.label ?? name}>
                {field(name)?.choices.find((c) => c.value === value)?.label ??
                  value}
              </Detail>
            ))}
            {backend.secretsSet.map((name) => (
              <Detail key={name} label={field(name)?.label ?? name}>
                <span className="text-muted-foreground">Saved, not shown</span>
              </Detail>
            ))}
          </dl>
          {warnings.length > 0 && (
            <section className="flex flex-col gap-2 rounded-lg bg-muted/50 px-3 py-2">
              <h3 className="text-sm font-medium">Good to know</h3>
              <Warnings warnings={warnings} />
            </section>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Detail({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-all">{children}</dd>
    </>
  )
}
