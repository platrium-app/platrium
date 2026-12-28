import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { MoreHorizontal, Pencil, Trash2 } from "lucide-react"
import { FormDialog } from "@/components/custom/FormDialog"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import type { StoragePool } from "@/edition/types"
import { PoolSelect } from "@/pages/admin/storage-backends/PoolSelect"
import { DEFAULT_POOL } from "@/pages/admin/storage-backends/types"
import {
  REMOVE_STORAGE_POOL,
  RENAME_STORAGE_POOL,
  SET_STORAGE_BACKEND_POOL,
} from "./poolQueries"
import { REFETCH, useTenantStorage } from "./useTenantStorage"

/** Renames or removes a storage pool. The default one always stays as it is. */
export function PoolMenu({
  pool,
  isEmpty,
}: {
  pool: StoragePool
  isEmpty: boolean
}) {
  const { data } = useTenantStorage()
  const [open, setOpen] = useState<"rename" | "remove" | null>(null)
  const [rename] = useMutation(RENAME_STORAGE_POOL, REFETCH)
  const [remove] = useMutation(REMOVE_STORAGE_POOL, REFETCH)
  if (pool.id === DEFAULT_POOL) return null
  const isUsed = !data || data.tenantStorage.some((t) => t.pool === pool.id)
  const close = () => setOpen(null)

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <Button
              variant="ghost"
              size="icon"
              className="-ml-1 size-7 shrink-0"
              aria-label={`Actions for the pool ${pool.name}`}
            />
          }
        >
          <MoreHorizontal className="size-4 text-muted-foreground" />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="min-w-44">
          <DropdownMenuItem onClick={() => setOpen("rename")}>
            <Pencil />
            Rename
          </DropdownMenuItem>
          <DropdownMenuItem
            variant="destructive"
            disabled={!isEmpty || isUsed}
            onClick={() => setOpen("remove")}
          >
            <Trash2 />
            Remove
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <NamePromptModal
        isOpen={open === "rename"}
        onClose={close}
        title="Rename storage pool"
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

/** Asks for another pool for storage that has no files. */
export function ChangePoolDialog({
  backend,
  pools,
  onClose,
}: {
  backend: { id: string; name: string; pool: string }
  pools: StoragePool[]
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
