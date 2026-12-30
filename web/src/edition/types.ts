import type { ComponentType } from "react"
import type { NavItem } from "@/components/sidebar/nav-config"
import type { Permission } from "@/graphql/graphql"
import type { ConnectionType } from "@/pages/admin/idp/connections/types"

/** An admin page that only some editions have. */
export type EditionAdminPage = NavItem & {
  /** The label of the group in the admin console it is in, which may be a new one. */
  group: string
  requires: Permission
  view: ComponentType
}

export type StoragePool = { id: string; name: string }

/** What an edition adds to the web app. */
export type Edition = {
  adminPages: EditionAdminPage[]
  /** Buttons at the top of the page with the storage backends. */
  StorageActions?: ComponentType
  /** What else there is to know about storage. */
  poolFacts?: string[]
  /** What can be done with a storage pool. */
  PoolMenu?: ComponentType<{ pool: StoragePool; isEmpty: boolean }>
  /** The part of a pool's card with the tenants that use it. */
  PoolTenants?: ComponentType<{ pool: StoragePool; canAdd: boolean }>
  /** Asks for another pool for a storage backend. */
  ChangePoolDialog?: ComponentType<{
    backend: { id: string; name: string; pool: string }
    pools: StoragePool[]
    onClose: () => void
  }>
  /** More kinds of identity providers. */
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  connectionTypes?: ConnectionType<any>[]
  /** What signing in shows instead of the form of the server's own organization. */
  Login?: ComponentType<{ alias?: string }>
}
