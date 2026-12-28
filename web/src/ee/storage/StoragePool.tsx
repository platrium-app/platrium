import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import {
  Building2Icon,
  MoreHorizontal,
  Pencil,
  Trash2,
  UserPlusIcon,
} from "lucide-react"
import { FormDialog } from "@/components/custom/FormDialog"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import type { StoragePool as Pool } from "@/edition/types"
import { PoolSelect } from "@/pages/admin/storage-backends/PoolSelect"
import { DEFAULT_POOL, poolName } from "@/pages/admin/storage-backends/types"
import { TENANTS } from "../tenants/tenantQueries"
import {
  REMOVE_STORAGE_POOL,
  RENAME_STORAGE_POOL,
  SET_STORAGE_BACKEND_POOL,
  SET_TENANT_STORAGE_POOL,
  type TenantStorageNode,
} from "./poolQueries"
import { TenantPoolDialog } from "./TenantPoolDialog"
import {
  isMoving,
  REFETCH,
  stageOf,
  useTenantStorage,
} from "./useTenantStorage"

/** The tenants of a storage pool, and what can be done with it. */
export function StoragePool({
  pool,
  isEmpty,
}: {
  pool: Pool
  isEmpty: boolean
}) {
  const { data } = useTenantStorage()
  const [open, setOpen] = useState<"assign" | "rename" | "remove" | null>(null)
  const [tenant, setTenant] = useState<TenantStorageNode | null>(null)
  const [rename] = useMutation(RENAME_STORAGE_POOL, REFETCH)
  const [remove] = useMutation(REMOVE_STORAGE_POOL, REFETCH)
  const isDefault = pool.id === DEFAULT_POOL
  const inPool = data?.tenantStorage.filter((t) => t.pool === pool.id) ?? []
  // The default pool has everybody else, so only those that still move there are worth a word.
  const shown = isDefault ? inPool.filter((t) => stageOf(t)) : inPool
  const close = () => setOpen(null)

  return (
    <>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
        {isDefault && (
          <span className="text-xs text-muted-foreground">
            Used by all tenants without their own pool
          </span>
        )}
        {!isDefault && data && inPool.length === 0 && (
          <span className="text-xs text-muted-foreground">No tenants</span>
        )}
        {shown.map((t) => (
          <Button
            key={t.tenantId}
            variant="outline"
            size="xs"
            className="max-w-full"
            onClick={() => setTenant(t)}
          >
            {isMoving(t) && t.move?.state === "RUNNING" ? (
              <Spinner className="size-3" />
            ) : (
              <Building2Icon className="text-muted-foreground" />
            )}
            <span className="truncate">{t.tenantName}</span>
            {stageOf(t) && (
              <span className="font-normal text-muted-foreground tabular-nums">
                {stageOf(t)}
              </span>
            )}
          </Button>
        ))}
      </div>
      {!isDefault && (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="icon"
                className="size-7 shrink-0"
                aria-label={`Actions for the pool ${pool.name}`}
              />
            }
          >
            <MoreHorizontal className="size-4 text-muted-foreground" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-44">
            <DropdownMenuItem
              disabled={isEmpty}
              onClick={() => setOpen("assign")}
            >
              <UserPlusIcon />
              Add tenant
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => setOpen("rename")}>
              <Pencil />
              Rename
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              variant="destructive"
              disabled={!isEmpty || inPool.length > 0}
              onClick={() => setOpen("remove")}
            >
              <Trash2 />
              Remove
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}

      {tenant && (
        <TenantPoolDialog
          tenant={{ id: tenant.tenantId, name: tenant.tenantName }}
          onClose={() => setTenant(null)}
        />
      )}
      {open === "assign" && (
        <AddTenantDialog
          pool={pool}
          has={inPool.map((t) => t.tenantId)}
          onClose={close}
        />
      )}
      <NamePromptModal
        isOpen={open === "rename"}
        onClose={close}
        title="Rename pool"
        initialValue={pool.name}
        onSubmit={async (name) => {
          await rename({ variables: { id: pool.id, name } })
        }}
      />
      <ConfirmModal
        isOpen={open === "remove"}
        onClose={close}
        title={`Remove ${pool.name}?`}
        description="It has no storage and no tenants, so no files are affected."
        confirmLabel="Remove"
        onConfirm={() => remove({ variables: { id: pool.id } })}
      />
    </>
  )
}

/** Asks which tenant moves to a pool. */
function AddTenantDialog({
  pool,
  has,
  onClose,
}: {
  pool: Pool
  has: string[]
  onClose: () => void
}) {
  const { data } = useQuery(TENANTS, { fetchPolicy: "cache-and-network" })
  const tenants = (data?.tenants ?? []).filter((t) => !has.includes(t.id))
  const [tenantId, setTenantId] = useState<string | null>(null)
  const [save] = useMutation(SET_TENANT_STORAGE_POOL, REFETCH)
  return (
    <FormDialog
      title={`Add a tenant to ${poolName(pool)}`}
      description="New files of the tenant go to this pool right away. Existing files are moved there in the background and stay available."
      submitLabel="Move to pool"
      canSubmit={tenantId !== null}
      onClose={onClose}
      onSubmit={() =>
        save({ variables: { tenantId: tenantId!, pool: pool.id } })
      }
    >
      {(saving) => (
        <div className="flex flex-col gap-2">
          <Label htmlFor="pool-tenant">Tenant</Label>
          <Select
            value={tenantId}
            onValueChange={setTenantId}
            items={Object.fromEntries(tenants.map((t) => [t.id, t.name]))}
            disabled={saving}
          >
            <SelectTrigger id="pool-tenant" className="w-full">
              <SelectValue placeholder="Choose a tenant" />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {tenants.map((t) => (
                  <SelectItem key={t.id} value={t.id}>
                    {t.name}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>
      )}
    </FormDialog>
  )
}

/** Asks for another pool for storage that has no files. */
export function ChangePoolDialog({
  backend,
  pools,
  onClose,
}: {
  backend: { id: string; name: string; pool: string }
  pools: Pool[]
  onClose: () => void
}) {
  const [pool, setPool] = useState(backend.pool)
  const [save] = useMutation(SET_STORAGE_BACKEND_POOL, REFETCH)
  return (
    <FormDialog
      title={`Change the pool of ${backend.name}`}
      description="Only storage without files can change its pool. Migrate its files to other storage first."
      canSubmit={pool !== backend.pool}
      onClose={onClose}
      onSubmit={() => save({ variables: { id: backend.id, pool } })}
    >
      {(saving) => (
        <PoolSelect
          pools={pools}
          value={pool}
          onChange={setPool}
          disabled={saving}
        />
      )}
    </FormDialog>
  )
}
