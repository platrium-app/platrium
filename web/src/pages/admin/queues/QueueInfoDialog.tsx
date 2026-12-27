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
import { backendName } from "./format"
import { QueueStateBadge } from "./QueueStateBadge"
import type { Checked, QueueNode } from "./types"

/** Everything about a queue, with the attributes that its backend needs. */
export function QueueInfoDialog({
  queue,
  checked,
  onClose,
}: {
  queue: QueueNode
  checked?: Checked
  onClose: () => void
}) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 font-mono break-all">
            {queue.name}
          </DialogTitle>
          <DialogDescription>
            Registered {formatDateTime(queue.createdAt)}
          </DialogDescription>
        </DialogHeader>
        <div className={cn(dialogLayout.body, "pb-6")}>
          {checked?.problem && (
            <p className="text-sm font-medium break-words text-destructive first-letter:uppercase">
              {checked.problem}
            </p>
          )}
          {checked?.warning && (
            <p className="text-sm break-words">{checked.warning}</p>
          )}
          {queue.replaced && (
            <p className="text-sm">
              The server uses another backend now. Nothing new gets into this
              queue, and the workers do what is left in it. You can remove it
              once it is empty.
            </p>
          )}
          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
            <Detail label="Status">
              <QueueStateBadge checked={checked} />
            </Detail>
            <Detail label="Backend">{backendName(queue.backend)}</Detail>
            <Detail label="Job Group">
              {queue.jobGroup ? (
                <span className="font-mono">{queue.jobGroup}</span>
              ) : (
                "No job group"
              )}
            </Detail>
            {queue.keyFields.length > 0 && (
              <Detail label="Keys">
                <span className="text-muted-foreground">
                  Its own, not shown
                </span>
              </Detail>
            )}
            <Detail label="Belongs to">
              {queue.ownerKind}{" "}
              <span className="font-mono">{queue.ownerId}</span>
            </Detail>
          </dl>
          {queue.attributes.length > 0 && (
            <section className="space-y-2">
              <h3 className="text-sm font-medium">Attributes</h3>
              <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 rounded-lg bg-muted/50 px-3 py-2 text-sm">
                {queue.attributes.map(({ name, value }) => (
                  <Detail key={name} label={name}>
                    <span className="font-mono">{value}</span>
                  </Detail>
                ))}
              </dl>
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
