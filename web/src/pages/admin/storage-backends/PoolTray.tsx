import { useState } from "react"
import edition from "@edition"
import { BoxesIcon, Plus } from "lucide-react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { cn } from "@/lib/utils"
import { BackendTile, type BackendAction } from "./BackendTile"
import { PoolSection } from "./PoolSection"
import { StrategyButton } from "./StrategyButton"
import {
  DEFAULT_POOL,
  moveTargets,
  poolName,
  uploadTargets,
  type BackendNode,
  type PoolNode,
} from "./types"

/** How many storage backends a pool shows. The others are in the list. */
const SHOWN = 6

/** A storage pool: whose files it is for, and its disks and buckets. */
export function PoolTray({
  pool,
  hasPools,
  backends,
  hasKeys,
  onAdd,
  onAction,
}: {
  pool: PoolNode
  /** Whether there are others. */
  hasPools: boolean
  /** Those in this pool, the oldest first. */
  backends: BackendNode[]
  hasKeys: (backend: BackendNode) => boolean
  /** Missing as long as nothing can be added. */
  onAdd?: () => void
  onAction: (action: BackendAction, backend: BackendNode) => void
}) {
  const targets = uploadTargets(pool, backends)
  const name = poolName(pool)
  const [all, setAll] = useState(false)
  // Those that take new files and those that need a look come first.
  const first = (b: BackendNode) =>
    targets.includes(b) || (b.state !== "CONNECTED" && b.state !== "DISABLED")
  const shown =
    backends.length > SHOWN
      ? [...backends.filter(first), ...backends.filter((b) => !first(b))].slice(
          0,
          SHOWN
        )
      : backends
  const tile = (b: BackendNode) => (
    <BackendTile
      key={b.id}
      backend={b}
      takesFiles={targets.includes(b) && backends.length > 1}
      canMove={moveTargets(b, backends).length > 0}
      hasPools={hasPools}
      hasKeys={hasKeys(b)}
      onAction={(action, backend) => {
        setAll(false)
        onAction(action, backend)
      }}
    />
  )
  return (
    <section aria-label={name} className="overflow-hidden rounded-3xl border">
      <header className="flex min-h-14 items-center gap-2.5 border-b bg-muted/60 px-4 py-2">
        <BoxesIcon className="size-4.5 shrink-0 text-muted-foreground" />
        <div className="min-w-0">
          <h2 className="truncate font-heading font-medium" title={name}>
            {name}
          </h2>
          {hasPools && pool.id === DEFAULT_POOL && (
            <p className="truncate text-xs text-muted-foreground max-sm:hidden">
              For tenants without their own pool
            </p>
          )}
        </div>
        {edition.PoolMenu && (
          <edition.PoolMenu pool={pool} isEmpty={backends.length === 0} />
        )}
        <div className="ml-auto flex shrink-0 items-center gap-2">
          <StrategyButton pool={pool} />
          {onAdd && (
            <Button
              variant="outline"
              size="sm"
              aria-label={`Add Storage Backend to ${name}`}
              onClick={onAdd}
            >
              <Plus />
              Add
              <span className="max-sm:hidden">Storage Backend</span>
            </Button>
          )}
        </div>
      </header>

      {backends.length > 0 ? (
        <div className="flex flex-col gap-5 p-4">
          {edition.PoolTenants && (
            <edition.PoolTenants pool={pool} canAdd={targets.length > 0} />
          )}
          <PoolSection title="Storage backends">
            <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,19rem),1fr))] gap-3">
              {shown.map(tile)}
            </ul>
            {backends.length > SHOWN && (
              <Button
                variant="secondary"
                size="xs"
                className="self-start"
                aria-label={`View all storage backends of ${name}`}
                onClick={() => setAll(true)}
              >
                View all {backends.length}
              </Button>
            )}
          </PoolSection>
        </div>
      ) : (
        <p className="p-4 text-sm text-muted-foreground">
          No storage yet. Add a disk or bucket, then choose its tenants.
        </p>
      )}

      {all && (
        <Dialog open onOpenChange={(open) => !open && setAll(false)}>
          <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
            <DialogHeader className={dialogLayout.header}>
              <DialogTitle>Storage backends</DialogTitle>
              <DialogDescription className="break-words">
                {`${name} has ${backends.length}, the oldest first.`}
              </DialogDescription>
            </DialogHeader>
            <ul className={cn(dialogLayout.body, "gap-3")}>
              {backends.map(tile)}
            </ul>
            <DialogFooter className={dialogLayout.footer}>
              <Button variant="outline" onClick={() => setAll(false)}>
                Close
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </section>
  )
}
