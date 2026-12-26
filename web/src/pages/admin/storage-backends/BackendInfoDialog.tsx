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
import { GoodToKnow } from "./SetupSteps"
import { nameOf, type BackendNode, type BackendType } from "./types"

/** Everything about a storage backend. */
export function BackendInfoDialog({
  backend,
  type,
  onClose,
}: {
  backend: BackendNode
  /** Undefined if this version of the server doesn't know it. */
  type?: BackendType
  onClose: () => void
}) {
  const field = (name: string) => type?.fields.find((f) => f.name === name)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">
            {nameOf(backend)}
          </DialogTitle>
          <DialogDescription>
            Added {formatDateTime(backend.createdAt)}
          </DialogDescription>
        </DialogHeader>
        <div className={cn(dialogLayout.body, "pb-6")}>
          {backend.problem && (
            <p className="text-sm font-medium break-words text-destructive first-letter:uppercase">
              {backend.problem}
            </p>
          )}
          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
            <Detail label="Status">
              <BackendStateBadge backend={backend} />
            </Detail>
            <Detail label="Backend">{backend.typeTitle}</Detail>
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
          <GoodToKnow backend={backend} />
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
