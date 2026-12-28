import type { ComponentType } from "react"
import type { NavItem } from "@/components/sidebar/nav-config"
import type { Permission } from "@/graphql/graphql"

/** An admin page that only some editions have. */
export type EditionAdminPage = NavItem & {
  /** The label of the group in the admin console it is in, which may be a new one. */
  group: string
  requires: Permission
  view: ComponentType
}

/** What an edition adds to the web app. */
export type Edition = {
  adminPages: EditionAdminPage[]
  /** Buttons at the top of the page with the storage backends. */
  StorageActions?: ComponentType
  /** What signing in shows instead of the form of the server's own organization. */
  Login?: ComponentType<{ alias?: string }>
}
