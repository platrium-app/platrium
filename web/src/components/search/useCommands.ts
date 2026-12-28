import type { ElementType } from "react"
import { FolderRoot, LogOutIcon } from "lucide-react"

import {
  ACCOUNT_NAV_ITEMS,
  ADMIN_NAV,
  MAIN_NAV,
  SHARED_DRIVES_ENTRY,
  type NavItem,
} from "@/components/sidebar/nav-config"
import { useTheme } from "@/components/theme-provider"
import { THEMES } from "@/components/themes"
import { usePermissions } from "@/hooks/usePermissions"
import { logout } from "@/lib/logout"
import { simplify } from "@/lib/simplify"
import { useHost } from "@/universal/host"
import { useDrives } from "@/pages/drives/useDrives"

/** Something other than a file that the search window offers. It opens a page or does something. */
export type AppCommand = {
  id: string
  group: string
  label: string
  icon: ElementType
  /** Found by nothing else than these, for what mustn't happen by accident. */
  onlyFor?: string[]
} & ({ path: string } | { run: () => void })

/**
 * Everything the user can go to or do. It has no list of its own: the pages come
 * from nav-config, as in the sidebar, and the rest from what the app's menus use.
 */
export function useCommands(): AppCommand[] {
  const { can } = usePermissions()
  const { drives } = useDrives()
  const { setTheme } = useTheme()
  const { isApp } = useHost()

  const pages = (group: string, items: NavItem[]): AppCommand[] =>
    items
      .filter((item) => !item.requires || can(item.requires))
      .map(({ id, label, icon, path }) => ({ id, group, label, icon, path }))

  return [
    ...pages("Pages", [
      ...MAIN_NAV.flatMap((section) => section.items),
      SHARED_DRIVES_ENTRY,
    ]),
    ...drives.map((drive) => ({
      id: `drive-${drive.id}`,
      group: "Drives",
      label: drive.name,
      icon: FolderRoot,
      path: `/folder/${drive.id}`,
    })),
    ...pages("Settings", ACCOUNT_NAV_ITEMS),
    ...THEMES.map(({ value, label, icon }) => ({
      id: `theme-${value}`,
      group: "Settings",
      label: `Theme: ${label}`,
      icon,
      run: () => setTheme(value),
    })),
    // The desktop app can have several accounts, and signs out in its own menu.
    ...(isApp
      ? []
      : [
          {
            id: "log-out",
            group: "Settings",
            label: "Log out",
            icon: LogOutIcon,
            // "log" and Enter may be meant for a file.
            onlyFor: ["log out", "logout", "sign out"],
            run: () => void logout(),
          },
        ]),
    ...pages(
      "Admin Console",
      ADMIN_NAV.flatMap((section) => section.items)
    ),
  ]
}

/** How long a text must be to find commands by the name of their group too. */
const GROUP_MIN = 3

/** The commands where every word of the text starts a word, those with it in the label first. */
export function findCommands(commands: AppCommand[], text: string) {
  const words = simplify(text).split(/\s+/).filter(Boolean)
  const has = (where: string) => {
    const there = simplify(where).split(/[^\p{L}\p{N}]+/u)
    return words.every((word) => there.some((t) => t.startsWith(word)))
  }
  const typed = words.join(" ")
  const byLabel = commands.filter((c) =>
    c.onlyFor ? c.onlyFor.includes(typed) : has(c.label)
  )
  if (text.length < GROUP_MIN) return byLabel
  return [
    ...byLabel,
    ...commands.filter(
      (c) => !c.onlyFor && !byLabel.includes(c) && has(`${c.group} ${c.label}`)
    ),
  ]
}
