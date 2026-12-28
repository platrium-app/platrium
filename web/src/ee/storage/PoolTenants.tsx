import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import {
  ArrowRightLeftIcon,
  Building2Icon,
  ChartNoAxesColumnIcon,
  Plus,
  Undo2Icon,
} from "lucide-react"
import { FormDialog } from "@/components/custom/FormDialog"
import { InfoList, InfoPopover } from "@/components/custom/InfoPopover"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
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
import type { StoragePool } from "@/edition/types"
import { PoolSection } from "@/pages/admin/storage-backends/PoolCard"
import { DEFAULT_POOL, poolName } from "@/pages/admin/storage-backends/types"
import {
  SET_TENANT_STORAGE_POOL,
  TENANT_NAMES,
  type TenantStorageNode,
} from "./poolQueries"
import { SharesFiles, TenantPoolDialog } from "./TenantPoolDialog"
import {
  isMoving,
  REFETCH,
  stageOf,
  useSharesFiles,
  useTenantStorage,
} from "./useTenantStorage"

/** How many tenants a card shows at first. */
const SHOWN = 8

const FACTS = [
  "Every tenant uses exactly one pool, and its files can be in any storage there.",
  "Tenants without a pool of their own are in the default pool. Taking one out of another pool moves it back there.",
  "When a tenant changes its pool, new files go to the new one right away. The others follow in the background and stay available.",
  "A pool other than the default one needs deduplication within each tenant.",
]

type Tenant = { id: string; name: string; storage?: TenantStorageNode }

/** The tenants that use a storage pool. */
export function PoolTenants({
  pool,
  canAdd,
}: {
  pool: StoragePool
  canAdd: boolean
}) {
  const { data: names } = useQuery(TENANT_NAMES, {
    fetchPolicy: "cache-and-network",
  })
  const { data } = useTenantStorage()
  const [all, setAll] = useState(false)
  const [adding, setAdding] = useState(false)
  const [dialog, setDialog] = useState<{ tenant: Tenant; to?: string } | null>(
    null
  )

  const storage = new Map(data?.tenantStorage.map((t) => [t.tenantId, t]))
  const tenants: Tenant[] = data
    ? (names?.tenants ?? [])
        .map((t) => ({ ...t, storage: storage.get(t.id) }))
        .filter((t) => (t.storage?.pool ?? DEFAULT_POOL) === pool.id)
        // Those whose files move come first, so that nobody has to look for them.
        .sort(
          (a, b) => Number(isMoving(b.storage)) - Number(isMoving(a.storage))
        )
    : []
  const others = (names?.tenants.length ?? 0) - tenants.length
  const hasPools = (data?.storagePools.length ?? 0) > 1

  return (
    <PoolSection
      title="Tenants"
      count={tenants.length}
      info={
        <InfoPopover title="Tenants and pools">
          <InfoList facts={FACTS} />
        </InfoPopover>
      }
      action={
        others > 0 && (
          <Button
            variant="ghost"
            size="xs"
            disabled={!canAdd}
            aria-label={`Add a tenant to ${poolName(pool)}`}
            onClick={() => setAdding(true)}
          >
            <Plus />
            Add
          </Button>
        )
      }
    >
      <div className="flex max-h-56 flex-wrap gap-1.5 overflow-y-auto py-1.5">
        {names && tenants.length === 0 && (
          <p className="text-sm text-muted-foreground">
            No tenant uses this pool yet.
          </p>
        )}
        {(all ? tenants : tenants.slice(0, SHOWN)).map((t) =>
          hasPools ? (
            <TenantMenu
              key={t.id}
              tenant={t}
              inDefault={pool.id === DEFAULT_POOL}
              onOpen={(to) => setDialog({ tenant: t, to })}
            />
          ) : (
            <Badge key={t.id} variant="outline" className="max-w-full">
              <Building2Icon className="text-muted-foreground" />
              <span className="truncate">{t.name}</span>
            </Badge>
          )
        )}
        {tenants.length > SHOWN && (
          <Button variant="ghost" size="xs" onClick={() => setAll(!all)}>
            {all ? "Show fewer" : `${tenants.length - SHOWN} more`}
          </Button>
        )}
      </div>

      {dialog && (
        <TenantPoolDialog
          tenant={dialog.tenant}
          to={dialog.to}
          onClose={() => setDialog(null)}
        />
      )}
      {adding && (
        <AddTenantDialog
          pool={pool}
          has={tenants.map((t) => t.id)}
          onClose={() => setAdding(false)}
        />
      )}
    </PoolSection>
  )
}

/** A tenant, and where it can go. */
function TenantMenu({
  tenant,
  inDefault,
  onOpen,
}: {
  tenant: Tenant
  inDefault: boolean
  /** Without a pool, it shows how far the files are if they move. */
  onOpen: (to?: string) => void
}) {
  const { storage } = tenant
  const stage = stageOf(storage)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button variant="outline" size="xs" className="max-w-full min-w-0" />
        }
      >
        {isMoving(storage) && storage?.move?.state === "RUNNING" ? (
          <Spinner className="size-3" />
        ) : (
          <Building2Icon className="text-muted-foreground" />
        )}
        <span className="truncate">{tenant.name}</span>
        {stage && (
          <span className="font-normal text-muted-foreground tabular-nums">
            {stage}
          </span>
        )}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="min-w-60">
        {stage && (
          <DropdownMenuItem onClick={() => onOpen()}>
            <ChartNoAxesColumnIcon />
            Migration progress
          </DropdownMenuItem>
        )}
        <DropdownMenuItem onClick={() => onOpen(storage?.pool ?? DEFAULT_POOL)}>
          <ArrowRightLeftIcon />
          Move to another pool
        </DropdownMenuItem>
        {!inDefault && (
          <DropdownMenuItem onClick={() => onOpen(DEFAULT_POOL)}>
            <Undo2Icon />
            Move back to the default pool
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** Asks which tenant moves to a pool. */
function AddTenantDialog({
  pool,
  has,
  onClose,
}: {
  pool: StoragePool
  has: string[]
  onClose: () => void
}) {
  const { data } = useQuery(TENANT_NAMES)
  const tenants = (data?.tenants ?? []).filter((t) => !has.includes(t.id))
  const [tenantId, setTenantId] = useState<string | null>(null)
  const shares = useSharesFiles() && pool.id !== DEFAULT_POOL
  const [save] = useMutation(SET_TENANT_STORAGE_POOL, REFETCH)
  return (
    <FormDialog
      title={`Add a tenant to ${poolName(pool)}`}
      description="The tenant leaves the pool it uses now. Its new files go to this one right away, and the others are moved in the background and stay available."
      submitLabel="Move to pool"
      canSubmit={tenantId !== null && !shares}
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
          {shares && <SharesFiles />}
        </div>
      )}
    </FormDialog>
  )
}
