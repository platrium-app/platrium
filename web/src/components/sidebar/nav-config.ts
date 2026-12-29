// Every page the user can go to. The sidebar, the profile menu and the search window
// all show these lists, so a page that is added here is in all of them.
import type { ElementType } from "react"
import {
  AppWindow,
  BookUser,
  Clock,
  HardDrive,
  Home,
  KeyRound,
  Layers,
  ListChecks,
  Server,
  ShieldAlert,
  Settings,
  Smartphone,
  User,
  Users,
  Trash2,
} from "lucide-react"
import edition from "@edition"
import type { Permission } from "@/graphql/graphql"

export type NavItem = {
  id: string
  label: string
  icon: ElementType
  path: string
  /** Shown only to users holding this permission. */
  requires?: Permission
}

/** Pages that are shown together. */
export type NavGroup = { label?: string; items: NavItem[] }

/** Which sidebar panel is showing. The URL decides, so deep links and back/forward just work. */
export type SidebarPanelId = "main" | "admin"

/** Panels left to right; the switcher slides between neighbours in this order. */
export const SIDEBAR_PANEL_ORDER: SidebarPanelId[] = ["main", "admin"]

export const ADMIN_PATH_PREFIX = "/admin"

export function panelFor(pathname: string): SidebarPanelId {
  return pathname === ADMIN_PATH_PREFIX ||
    pathname.startsWith(`${ADMIN_PATH_PREFIX}/`)
    ? "admin"
    : "main"
}

/** The everyday pages. The drives follow them in the sidebar. */
export const MAIN_NAV: NavGroup[] = [
  {
    items: [
      { id: "home", label: "Home", icon: Home, path: "/home" },
      { id: "recent", label: "Recent", icon: Clock, path: "/recent" },
    ],
  },
  {
    label: "Locations",
    items: [
      { id: "shared", label: "Shared with me", icon: Users, path: "/shared" },
      { id: "trash", label: "Trash", icon: Trash2, path: "/trash" },
    ],
  },
]

/** The list of all shared drives. */
export const SHARED_DRIVES_ENTRY: NavItem = {
  id: "shared-drives",
  label: "Shared Drives",
  icon: BookUser,
  path: "/shared-drives",
}

/** The user's own settings, in the profile menu. */
export const ACCOUNT_NAV_ITEMS: NavItem[] = [
  {
    id: "devices",
    label: "Devices & Apps",
    icon: Smartphone,
    path: "/settings/devices",
  },
]

/** The way into the admin console, in the profile menu. */
export const ADMIN_CONSOLE_ENTRY: NavItem = {
  id: "admin-console",
  label: "Admin Console",
  icon: Settings,
  path: `${ADMIN_PATH_PREFIX}/users`,
  requires: "USERS_READ",
}

/** Admin console pages. */
export const ADMIN_NAV: NavGroup[] = withEdition([
  {
    label: "Users & Groups",
    items: [
      {
        id: "admin-users",
        label: "Users",
        icon: User,
        path: `${ADMIN_PATH_PREFIX}/users`,
        requires: "USERS_READ",
      },
      {
        id: "admin-groups",
        label: "Groups",
        icon: Users,
        path: `${ADMIN_PATH_PREFIX}/groups`,
        requires: "USERS_READ",
      },
    ],
  },
  {
    label: "Security",
    items: [
      {
        id: "admin-identity-providers",
        label: "Identity Providers",
        icon: KeyRound,
        path: `${ADMIN_PATH_PREFIX}/identity-providers`,
        requires: "IDP_MANAGE",
      },
    ],
  },
  {
    label: "Files",
    items: [
      {
        id: "admin-storage",
        label: "Quotas",
        icon: HardDrive,
        path: `${ADMIN_PATH_PREFIX}/storage`,
        requires: "STORAGE_MANAGE",
      },
      {
        id: "admin-confidentiality",
        label: "Confidentiality",
        icon: ShieldAlert,
        path: `${ADMIN_PATH_PREFIX}/confidentiality`,
        requires: "TAGS_MANAGE",
      },
      {
        id: "admin-workspace",
        label: "Platrium WorkSpace",
        icon: AppWindow,
        path: `${ADMIN_PATH_PREFIX}/workspace`,
        requires: "WORKSPACE_MANAGE",
      },
    ],
  },
  {
    // Only administrators of the native tenant hold these permissions.
    label: "Cluster Administration",
    items: [
      {
        id: "admin-storage-backends",
        label: "Storage",
        icon: Server,
        path: `${ADMIN_PATH_PREFIX}/storage-backends`,
        requires: "STORAGE_BACKENDS_MANAGE",
      },
      {
        id: "admin-jobs",
        label: "Jobs",
        icon: ListChecks,
        path: `${ADMIN_PATH_PREFIX}/jobs`,
        requires: "JOBS_MANAGE",
      },
      {
        id: "admin-queues",
        label: "Queues",
        icon: Layers,
        path: `${ADMIN_PATH_PREFIX}/queues`,
        requires: "QUEUES_READ",
      },
    ],
  },
])

/** Adds the admin pages of this edition to the groups they name. */
function withEdition(groups: NavGroup[]): NavGroup[] {
  for (const page of edition.adminPages) {
    const group = groups.find((g) => g.label === page.group)
    if (group) group.items.push(page)
    else groups.push({ label: page.group, items: [page] })
  }
  return groups
}
