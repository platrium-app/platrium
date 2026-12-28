import type { ReactNode } from "react"
import edition from "@edition"
import { BoxesIcon, Plus } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { BackendRow, type BackendAction } from "./BackendRow"
import {
  moveTargets,
  nameOf,
  poolName,
  type BackendNode,
  type PoolNode,
} from "./types"

/** A storage pool with the storage in it and the tenants that use it. */
export function PoolCard({
  pool,
  pools,
  backends,
  hasKeys,
  onAdd,
  onAction,
}: {
  pool: PoolNode
  pools: PoolNode[]
  /** Those in this pool, the oldest first. */
  backends: BackendNode[]
  hasKeys: (backend: BackendNode) => boolean
  /** Missing as long as nothing can be added. */
  onAdd?: () => void
  onAction: (action: BackendAction, backend: BackendNode) => void
}) {
  // The server chooses in the same way.
  const target = backends.find((b) => b.state === "CONNECTED")
  return (
    <Card size="sm">
      <CardHeader>
        <CardTitle className="flex min-w-0 items-center gap-2">
          <BoxesIcon className="size-4 shrink-0 text-muted-foreground" />
          <h2 className="truncate" title={poolName(pool)}>
            {poolName(pool)}
          </h2>
        </CardTitle>
        <CardDescription className="truncate">
          {target ? (
            <>
              New files go to{" "}
              <span className="text-foreground">{nameOf(target)}</span>
            </>
          ) : (
            "No connected storage"
          )}
        </CardDescription>
        {edition.PoolMenu && (
          <CardAction>
            <edition.PoolMenu pool={pool} isEmpty={backends.length === 0} />
          </CardAction>
        )}
      </CardHeader>

      <PoolSection
        title="Storage backends"
        count={backends.length}
        action={
          onAdd && (
            <Button
              variant="ghost"
              size="xs"
              aria-label={`Add a storage backend to ${poolName(pool)}`}
              onClick={onAdd}
            >
              <Plus />
              Add
            </Button>
          )
        }
      >
        {backends.length > 0 ? (
          <ul className="divide-y">
            {backends.map((b) => (
              <BackendRow
                key={b.id}
                backend={b}
                canMove={moveTargets(b, backends).length > 0}
                hasPools={pools.length > 1}
                hasKeys={hasKeys(b)}
                onAction={onAction}
              />
            ))}
          </ul>
        ) : (
          <p className="py-2 text-sm text-muted-foreground">
            Add a disk or bucket before tenants can use this pool.
          </p>
        )}
      </PoolSection>

      {edition.PoolTenants && (
        <edition.PoolTenants pool={pool} canAdd={target !== undefined} />
      )}
    </Card>
  )
}

/** A titled part of the card of a pool. */
export function PoolSection({
  title,
  count,
  info,
  action,
  children,
}: {
  title: string
  count?: number
  info?: ReactNode
  action?: ReactNode
  children: ReactNode
}) {
  return (
    <CardContent className="flex flex-col gap-1 border-t pt-3">
      <div className="flex h-6 items-center gap-1.5 text-xs font-medium text-muted-foreground">
        <h3>{title}</h3>
        {count !== undefined && <span className="tabular-nums">{count}</span>}
        {info}
        <div className="-mr-2 ml-auto">{action}</div>
      </div>
      {children}
    </CardContent>
  )
}
