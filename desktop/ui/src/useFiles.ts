import { useMemo } from "react"
import { AppWindow, FolderSearch, HardDriveDownload, HardDriveUpload, LayoutGrid } from "lucide-react"
import { canDownloadItems, client, GET_DRIVES, GET_FOLDER_INFO, type FileAction, type Host } from "web"
import { keep, openItem, type Agent } from "./native"
import { useWay } from "./openWith"

/** The IDs of the folders an item is in, from the drive on. */
async function foldersOf(id: string) {
  const { data } = await client.query({ query: GET_FOLDER_INFO, variables: { id } })
  return data?.item?.path?.map((folder) => folder.id) ?? []
}

async function open(id: string, name: string, way: "app" | "choose" | "folder") {
  // Without a connection, it may still be known where it is.
  const folders = await foldersOf(id).catch(() => [])
  await openItem({ folders, id, name, way })
}

/** The files on this computer are those of the user's drives. */
async function checkIsInDrives(ids: string[]) {
  const { data } = await client.query({ query: GET_DRIVES })
  const drives = new Set(data?.drives.map((drive) => drive.id))
  for (const id of ids) {
    const [top = id] = await foldersOf(id)
    if (!drives.has(top)) throw new Error("Only what is in one of your drives can be kept offline.")
  }
}

/** What the pages can do with files here, which is more than in a browser. */
export function useFiles(address: string, agent: Agent | undefined, refresh: () => Promise<void>, onError: (error: unknown) => void): Host {
  const kept = agent?.kept
  const exists = !!agent?.exists
  const way = useWay()
  return useMemo(() => {
    const all = new Set(kept)
    const attempt = (work: () => Promise<unknown>) => () => void work().catch(onError)
    return {
      address,
      isApp: true,
      opensElsewhere: (hasPreview) => way === "app" || (way === "app-without-preview" && !hasPreview),
      isKept: (id) => all.has(id),
      fileActions(items) {
        const actions: FileAction[] = []
        if (!canDownloadItems(items)) return actions
        const [{ id, name, type }] = items
        if (items.length === 1 && type === "FILE") {
          actions.push({ id: "open", label: "Open in app", icon: AppWindow, run: attempt(() => open(id, name, "app")) })
          actions.push({ id: "open-with", label: "Open with…", icon: LayoutGrid, run: attempt(() => open(id, name, "choose")) })
        }
        if (!exists) return actions
        const ids = items.map((item) => item.id)
        const set = (value: boolean) =>
          attempt(async () => {
            if (value) await checkIsInDrives(ids)
            await keep(ids, value)
            await refresh()
          })
        actions.push(
          ids.every((id) => all.has(id))
            ? { id: "keep", label: "Don't keep offline", icon: HardDriveUpload, run: set(false) }
            : { id: "keep", label: "Keep offline", icon: HardDriveDownload, run: set(true) }
        )
        if (items.length === 1) {
          actions.push({ id: "show", label: "Show in folder", icon: FolderSearch, run: attempt(() => open(id, name, "folder")) })
        }
        return actions
      },
    }
  }, [address, way, kept, exists, refresh, onError])
}
