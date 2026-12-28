import edition from "@edition"
import { BoxesIcon, Plus } from "lucide-react"
import { Button } from "@/components/ui/button"
import { BackendTile, type BackendAction } from "./BackendTile"
import { PoolSection } from "./PoolSection"
import {
  DEFAULT_POOL,
  moveTargets,
  poolName,
  type BackendNode,
  type PoolNode,
} from "./types"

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
  // The server chooses in the same way.
  const target = backends.find((b) => b.state === "CONNECTED")
  const name = poolName(pool)
  return (
    <section aria-label={name} className="overflow-hidden rounded-3xl border">
      <header className="flex min-h-14 items-center gap-2.5 border-b bg-muted/60 px-4">
        <BoxesIcon className="size-4.5 shrink-0 text-muted-foreground" />
        <h2 className="truncate font-heading font-medium" title={name}>
          {name}
        </h2>
        {hasPools && pool.id === DEFAULT_POOL && (
          <p className="min-w-0 truncate text-xs text-muted-foreground max-sm:hidden">
            For every tenant without a pool of its own
          </p>
        )}
        <div className="ml-auto flex shrink-0 items-center gap-1">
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
          {edition.PoolMenu && (
            <edition.PoolMenu pool={pool} isEmpty={backends.length === 0} />
          )}
        </div>
      </header>

      {backends.length > 0 ? (
        <div className="flex flex-col gap-5 p-4">
          {edition.PoolTenants && (
            <edition.PoolTenants pool={pool} canAdd={target !== undefined} />
          )}
          <PoolSection title="Storage backends">
            <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,19rem),1fr))] gap-3">
              {backends.map((b) => (
                <BackendTile
                  key={b.id}
                  backend={b}
                  takesFiles={b === target && backends.length > 1}
                  canMove={moveTargets(b, backends).length > 0}
                  hasPools={hasPools}
                  hasKeys={hasKeys(b)}
                  onAction={onAction}
                />
              ))}
            </ul>
          </PoolSection>
        </div>
      ) : (
        <p className="p-4 text-sm text-muted-foreground">
          No storage yet. Add a disk or bucket, then choose its tenants.
        </p>
      )}
    </section>
  )
}
