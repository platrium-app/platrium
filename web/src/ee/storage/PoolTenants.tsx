import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import {
  ArrowRightLeftIcon,
  ChartNoAxesColumnIcon,
  MoreHorizontal,
  Search,
  Undo2Icon,
} from "lucide-react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { FormDialog } from "@/components/custom/FormDialog"
import { InfoList, InfoPopover } from "@/components/custom/InfoPopover"
import { Avatar, AvatarFallback, AvatarGroup } from "@/components/ui/avatar"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group"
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
import { initials } from "@/components/modals/share/shareUtils"
import { cn } from "@/lib/utils"
import type { StoragePool } from "@/edition/types"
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

/** How many tenants a pool names. The others are in the list. */
const NAMED = 3

const FACTS = [
  "Every tenant uses exactly one pool, and its files can be in any storage there.",
  "Tenants without a pool of their own are in the standard pool.",
  "When a tenant changes its pool, new files go to the new one right away. The others follow in the background and stay available.",
  "A pool of its own needs deduplication within each tenant.",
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
  const [open, setOpen] = useState<
    "list" | "add" | { tenant: Tenant; to?: string } | null
  >(null)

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

  const moving = tenants.filter((t) => isMoving(t.storage))
  const named = tenants.slice(0, NAMED)
  const more = tenants.length - named.length

  if (!data || !names) return <div className="h-12" />
  return (
    <footer className="flex min-h-12 items-center gap-3 px-3 pt-2 pb-1 text-sm">
      {tenants.length > 0 ? (
        <>
          <AvatarGroup className="-space-x-1.5">
            {named.map((t) => (
              <TenantAvatar key={t.id} name={t.name} />
            ))}
          </AvatarGroup>
          <div className="min-w-0 flex-1">
            <p className="truncate">
              {listed([
                ...named.map((t) => t.name),
                ...(more > 0 ? [`${more} more`] : []),
              ])}
            </p>
            {moving.length > 0 && (
              <p className="truncate text-xs text-muted-foreground tabular-nums">
                {moving.length === 1
                  ? `Moving ${moving[0].name}: ${stageOf(moving[0].storage)}`
                  : `Moving ${moving.length} tenants`}
              </p>
            )}
          </div>
        </>
      ) : (
        <p className="flex-1 text-muted-foreground">
          {canAdd ? "No tenants yet" : "Add storage first, then tenants"}
        </p>
      )}
      {hasPools && (tenants.length > 0 || canAdd) && (
        <Button
          variant="outline"
          size="sm"
          aria-label={`Tenants of ${poolName(pool)}`}
          onClick={() => setOpen(tenants.length > 0 ? "list" : "add")}
        >
          {tenants.length > 0 ? "Manage" : "Add tenant"}
        </Button>
      )}

      {open === "list" && (
        <TenantsDialog
          pool={pool}
          tenants={tenants}
          onAdd={canAdd && others > 0 ? () => setOpen("add") : undefined}
          onOpen={(tenant, to) => setOpen({ tenant, to })}
          onClose={() => setOpen(null)}
        />
      )}
      {open === "add" && (
        <AddTenantDialog
          pool={pool}
          has={tenants.map((t) => t.id)}
          onClose={() => setOpen(null)}
        />
      )}
      {open !== null && typeof open === "object" && (
        <TenantPoolDialog
          tenant={open.tenant}
          to={open.to}
          onClose={() => setOpen(null)}
        />
      )}
    </footer>
  )
}

const listed = (names: string[]) =>
  new Intl.ListFormat("en", { type: "conjunction" }).format(names)

function TenantAvatar({ name }: { name: string }) {
  return (
    <Avatar size="sm">
      <AvatarFallback>{initials(name)[0]}</AvatarFallback>
    </Avatar>
  )
}

/** All tenants of a pool, to find one and move it. */
function TenantsDialog({
  pool,
  tenants,
  onAdd,
  onOpen,
  onClose,
}: {
  pool: StoragePool
  tenants: Tenant[]
  /** Missing if there is nobody to add, or nowhere for files to go. */
  onAdd?: () => void
  onOpen: (tenant: Tenant, to?: string) => void
  onClose: () => void
}) {
  const [search, setSearch] = useState("")
  const words = search.trim().toLowerCase()
  const found = tenants.filter((t) => t.name.toLowerCase().includes(words))
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="flex items-center gap-1.5 pr-8">
            <span className="truncate">Tenants of {poolName(pool)}</span>
            <InfoPopover title="Tenants and pools">
              <InfoList facts={FACTS} />
            </InfoPopover>
          </DialogTitle>
          <DialogDescription>
            {tenants.length === 1
              ? "One tenant keeps its files here."
              : `${tenants.length.toLocaleString()} tenants keep their files here.`}
          </DialogDescription>
        </DialogHeader>
        <div className={cn(dialogLayout.body, "gap-2")}>
          {tenants.length > 6 && (
            <InputGroup>
              <InputGroupAddon>
                <Search />
              </InputGroupAddon>
              <InputGroupInput
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Search by name"
                aria-label="Search tenants"
              />
            </InputGroup>
          )}
          <ul className="flex flex-col">
            {found.map((t) => (
              <li key={t.id} className="flex items-center gap-3 py-1.5">
                <TenantAvatar name={t.name} />
                <span className="min-w-0 flex-1 truncate text-sm">
                  {t.name}
                </span>
                {stageOf(t.storage) && (
                  <Button
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground tabular-nums"
                    onClick={() => onOpen(t)}
                  >
                    {isMoving(t.storage) &&
                      t.storage?.move?.state === "RUNNING" && (
                        <Spinner className="size-3" />
                      )}
                    {stageOf(t.storage)}
                  </Button>
                )}
                <TenantMenu
                  tenant={t}
                  inDefault={pool.id === DEFAULT_POOL}
                  onOpen={(to) => onOpen(t, to)}
                />
              </li>
            ))}
            {found.length === 0 && (
              <li className="py-2 text-sm text-muted-foreground">
                No tenants match.
              </li>
            )}
          </ul>
        </div>
        <DialogFooter className={dialogLayout.footer}>
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
          {onAdd && <Button onClick={onAdd}>Add tenant</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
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
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label={`Actions for ${tenant.name}`}
          />
        }
      >
        <MoreHorizontal className="size-4 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-60">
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
            Move back to the standard pool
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
