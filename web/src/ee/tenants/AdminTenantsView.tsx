import { useState } from "react"
import { useQuery } from "@apollo/client/react"
import { BoxesIcon, Building2, CircleAlertIcon, MoreHorizontal, Pencil, Plus, Search, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { StorageBar } from "@/components/storage/StorageBar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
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
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { cn } from "@/lib/utils"
import { DEFAULT_POOL } from "@/pages/admin/storage-backends/types"
import { EnterpriseButton } from "../license/EnterpriseButton"
import type { TenantStorageNode } from "../storage/poolQueries"
import { TenantPoolDialog } from "../storage/TenantPoolDialog"
import { stageOf, useFollowTenantStorage } from "../storage/useTenantStorage"
import { CreateTenantDialog, EditTenantDialog } from "./TenantDialogs"
import { TENANTS, type TenantNode } from "./tenantQueries"

// 12 columns; the button always takes the last (see UsersTable).
const COL = {
  tenant: "col-span-11 sm:col-span-5 md:col-span-4",
  users: "hidden md:col-span-1 md:block",
  usage: "hidden sm:col-span-6 sm:block md:col-span-4",
  created: "hidden md:col-span-2 md:block",
  edit: "col-span-1 col-start-12",
}

/** The organizations on this server. */
export default function AdminTenantsView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Tenants", icon: Building2 },
  ])
  const { data, loading, error } = useQuery(TENANTS, { fetchPolicy: "cache-and-network" })
  const [search, setSearch] = useState("")
  const { data: storage } = useFollowTenantStorage()
  const [dialog, setDialog] = useState<"create" | TenantNode | null>(null)
  const [poolOf, setPoolOf] = useState<TenantNode | null>(null)

  const words = search.trim().toLowerCase()
  const tenants = (data?.tenants ?? []).filter(
    (t) => t.name.toLowerCase().includes(words) || t.alias.includes(words)
  )

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <div className="flex shrink-0 flex-wrap items-center gap-2 px-1 pt-1 pb-3">
        <InputGroup className="min-w-52 flex-1 sm:max-w-xs">
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search by name or alias"
            aria-label="Search tenants"
          />
        </InputGroup>
        <EnterpriseButton className="ml-auto" onClick={() => setDialog("create")}>
          <Plus className="size-4" />
          <span>Add tenant</span>
        </EnterpriseButton>
      </div>

      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the tenants"
          description={error.message}
        />
      ) : tenants.length === 0 ? (
        <PlaceholderView icon={Building2} title="No tenants match" description="Try a different search." />
      ) : (
        <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
          <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
            <div className={COL.tenant}>Tenant</div>
            <div className={COL.users}>Users</div>
            <div className={COL.usage}>Storage</div>
            <div className={COL.created}>Created</div>
            <div className={COL.edit} />
          </div>
          <div className="w-full flex-1 overflow-auto">
            {tenants.map((tenant) => (
              <TenantRow
                key={tenant.id}
                tenant={tenant}
                pool={poolText(
                  storage?.storagePools ?? [],
                  storage?.tenantStorage.find((t) => t.tenantId === tenant.id)
                )}
                onEdit={() => setDialog(tenant)}
                onPool={(storage?.storagePools.length ?? 0) > 1 ? () => setPoolOf(tenant) : undefined}
              />
            ))}
          </div>
        </div>
      )}

      {dialog === "create" && <CreateTenantDialog onClose={() => setDialog(null)} />}
      {dialog && dialog !== "create" && (
        <EditTenantDialog tenant={dialog} onClose={() => setDialog(null)} />
      )}
      {poolOf && <TenantPoolDialog tenant={poolOf} onClose={() => setPoolOf(null)} />}
    </div>
  )
}

/** The pool of a tenant if it has one of its own, and how far its files are. */
function poolText(pools: { id: string; name: string }[], storage?: TenantStorageNode): string | null {
  if (!storage) return null
  const name =
    storage.pool === DEFAULT_POOL ? null : `Pool: ${pools.find((p) => p.id === storage.pool)?.name ?? storage.pool}`
  const stage = stageOf(storage)
  return [name ?? (stage && "Moving to the standard pool"), stage].filter(Boolean).join(" · ") || null
}

function TenantRow({
  tenant,
  pool,
  onEdit,
  onPool,
}: {
  tenant: TenantNode
  pool: string | null
  onEdit: () => void
  /** Missing if there is only one pool. */
  onPool?: () => void
}) {
  return (
    <div className="grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm text-foreground/90 transition-colors hover:bg-muted/50">
      <div className={cn("flex min-w-0 items-center gap-2", COL.tenant)}>
        <div className="min-w-0">
          <div className="truncate font-medium">{tenant.name}</div>
          <div className="truncate text-xs text-muted-foreground">{tenant.alias}</div>
        </div>
        {tenant.isNative && <Badge variant="secondary">Runs this server</Badge>}
      </div>
      <div className={COL.users}>{tenant.userCount.toLocaleString()}</div>
      <div className={cn("min-w-0 text-xs text-muted-foreground", COL.usage)}>
        <StorageBar
          storage={{
            storageUsed: tenant.storageUsed,
            versionsUsed: 0,
            storageQuota: tenant.storageLimit,
            countsVersions: true,
          }}
        />
        {pool && <div className="truncate pt-1">{pool}</div>}
      </div>
      <div className={cn("truncate text-xs text-muted-foreground", COL.created)}>
        {new Date(tenant.createdAt as string).toLocaleDateString(undefined, { dateStyle: "medium" })}
      </div>
      <div className={cn("flex items-center justify-end", COL.edit)}>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={<Button variant="ghost" size="icon" className="size-7" aria-label={`Actions for ${tenant.name}`} />}
          >
            <MoreHorizontal className="size-4 text-muted-foreground" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-44">
            <DropdownMenuItem onClick={onEdit}>
              <Pencil />
              Edit
            </DropdownMenuItem>
            {onPool && (
              <DropdownMenuItem onClick={onPool}>
                <BoxesIcon />
                Storage pool
              </DropdownMenuItem>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </div>
  )
}
