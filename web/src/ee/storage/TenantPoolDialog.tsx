import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { FormDialog } from "@/components/custom/FormDialog"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { MoveProgress } from "@/pages/admin/storage-backends/MoveFilesDialog"
import { PoolSelect } from "@/pages/admin/storage-backends/PoolSelect"
import { DEFAULT_POOL, poolName } from "@/pages/admin/storage-backends/types"
import {
  PAUSE_TENANT_STORAGE_MOVE,
  RESUME_TENANT_STORAGE_MOVE,
  SET_TENANT_STORAGE_POOL,
  type TenantStorageNode,
} from "./poolQueries"
import {
  isMoving,
  REFETCH,
  useSharesFiles,
  useTenantStorage,
} from "./useTenantStorage"

type Tenant = { id: string; name: string }

/** Shows how far moving the files of a tenant is, or asks which pool it uses. */
export function TenantPoolDialog({
  tenant,
  to,
  onClose,
}: {
  tenant: Tenant
  /** Asks right away, with this pool chosen at first. */
  to?: string
  onClose: () => void
}) {
  const { data } = useTenantStorage()
  const [choosing, setChoosing] = useState(to !== undefined)
  if (!data) return null
  const current = data.tenantStorage.find((t) => t.tenantId === tenant.id)
  const shows = isMoving(current) || (current?.move?.unreadable.length ?? 0) > 0
  if (current && shows && !choosing)
    return (
      <ProgressDialog
        tenant={current}
        pools={data.storagePools}
        onChoose={() => setChoosing(true)}
        onClose={onClose}
      />
    )
  return (
    <ChooseDialog
      tenant={tenant}
      pools={data.storagePools}
      current={current?.pool ?? DEFAULT_POOL}
      to={to}
      onClose={onClose}
    />
  )
}

function ChooseDialog({
  tenant,
  pools,
  current,
  to = current,
  onClose,
}: {
  tenant: Tenant
  pools: Tenant[]
  current: string
  to?: string
  onClose: () => void
}) {
  const shares = useSharesFiles()
  const [pool, setPool] = useState(to)
  const [save] = useMutation(SET_TENANT_STORAGE_POOL, REFETCH)
  return (
    <FormDialog
      title={`Storage pool of ${tenant.name}`}
      description="New files go to the chosen pool right away. Existing files are moved there in the background and stay available."
      submitLabel="Move to pool"
      canSubmit={pool !== current && !(shares && pool !== DEFAULT_POOL)}
      onClose={onClose}
      onSubmit={() => save({ variables: { tenantId: tenant.id, pool } })}
    >
      {(saving) => (
        <>
          <PoolSelect
            pools={pools}
            value={pool}
            onChange={setPool}
            disabled={saving}
          />
          {shares ? (
            <SharesFiles />
          ) : (
            <p className="text-sm text-muted-foreground">
              If no storage in its pool is connected, the tenant can&apos;t
              upload files. They never go to another pool.
            </p>
          )}
        </>
      )}
    </FormDialog>
  )
}

/** Why no tenant can have its own pool right now. */
export function SharesFiles() {
  return (
    <p className="text-sm text-muted-foreground">
      Deduplication is across all tenants, so they share stored files. Set it to
      within each tenant to give one its own pool.
    </p>
  )
}

function ProgressDialog({
  tenant,
  pools,
  onChoose,
  onClose,
}: {
  tenant: TenantStorageNode
  pools: Tenant[]
  onChoose: () => void
  onClose: () => void
}) {
  const [pause, pausing] = useMutation(PAUSE_TENANT_STORAGE_MOVE, REFETCH)
  const [resume, resuming] = useMutation(RESUME_TENANT_STORAGE_MOVE, REFETCH)
  const [again, starting] = useMutation(SET_TENANT_STORAGE_POOL, REFETCH)
  const busy = pausing.loading || resuming.loading || starting.loading
  const [error, setError] = useState<string | null>(null)
  const move = tenant.move!
  const pool = pools.find((p) => p.id === tenant.pool)
  const to = pool ? poolName(pool) : tenant.pool
  const paused = move.state === "PAUSED"
  const done = move.state === "DONE"
  const variables = { tenantId: tenant.tenantId }
  const run = async (action: () => Promise<unknown>) => {
    setError(null)
    try {
      await action()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">
            {done
              ? `${tenant.tenantName} uses ${to}`
              : `Moving ${tenant.tenantName} to ${to}`}
          </DialogTitle>
          <DialogDescription>
            {done
              ? "All readable files are in this pool."
              : paused
                ? "The migration is paused. All files stay available, and new ones already go to this pool."
                : "New files already go to this pool. The migration continues if you close this window."}
          </DialogDescription>
        </DialogHeader>
        <div className={dialogLayout.body}>
          <MoveProgress move={move} />
        </div>
        {error && <p className={dialogLayout.error}>{error}</p>}
        <DialogFooter className={dialogLayout.footer}>
          <Button variant="outline" onClick={onChoose} disabled={busy}>
            Change pool
          </Button>
          {(done || (move.problem && !paused)) && (
            <Button
              variant="outline"
              onClick={() =>
                run(() =>
                  done
                    ? again({ variables: { ...variables, pool: tenant.pool } })
                    : resume({ variables })
                )
              }
              disabled={busy}
            >
              Try again
            </Button>
          )}
          {done ? (
            <Button onClick={onClose}>Close</Button>
          ) : (
            <Button
              onClick={() =>
                run(() => (paused ? resume : pause)({ variables }))
              }
              disabled={busy}
            >
              {busy && <Spinner />}
              {paused ? "Resume" : "Pause"}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
