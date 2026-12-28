import { createContext, useContext } from "react"
import { Download, type LucideIcon } from "lucide-react"
import { canDownloadItems, downloadItems, type DownloadableItem } from "@/lib/utils"

/** Something to do with the contents of files. */
export interface FileAction {
  id: string
  label: string
  icon: LucideIcon
  run(): void
}

/** What the pages are shown in: a browser, or the desktop app. */
export interface Host {
  /** The server, such as https://files.example.org, for links that people pass on. */
  address: string
  /** The desktop app has no tabs, no service worker and no admin console. */
  isApp: boolean
  /** What to offer for these items, the most important first. */
  fileActions(items: readonly DownloadableItem[]): FileAction[]
  /**
   * Whether files open in another program at once, instead of here. It is not asked for those
   * that a WorkSpace app can open.
   */
  opensElsewhere(hasPreview: boolean): boolean
  /** Whether the user wants to have an item on this computer. */
  isKept(id: string): boolean
}

/** Without a provider, it is a browser. */
export const HostContext = createContext<Host>({
  address: window.location.origin,
  isApp: false,
  fileActions: (items) =>
    canDownloadItems(items)
      ? [{ id: "download", label: "Download", icon: Download, run: () => downloadItems(items) }]
      : [],
  opensElsewhere: () => false,
  isKept: () => false,
})

export const useHost = () => useContext(HostContext)
