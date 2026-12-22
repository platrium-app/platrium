import { clsx, type ClassValue } from "clsx"
import { twMerge } from "tailwind-merge"

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

export function constructRawContentUrl(fileId: string): string {
  return `/rawcontent/${fileId}`
}

export function triggerFileDownload(fileId: string, fileName?: string): void {
  const url = `${constructRawContentUrl(fileId)}?dl=1`
  const link = document.createElement("a")
  link.href = url
  if (fileName) {
    link.download = fileName
  }
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
}

/** What the download actions need to know about a selected item. */
export type DownloadableItem = { id: string; name: string; type: string; capabilities?: readonly string[] | null }

/** Files need DOWNLOAD; a folder is downloaded with what is in it, which needs LIST. */
export function canDownloadItems(items: readonly DownloadableItem[]): boolean {
  return (
    items.length > 0 &&
    items.every((i) => (i.capabilities ?? []).includes(i.type === "FOLDER" ? "LIST" : "DOWNLOAD"))
  )
}

/** Most items one archive link carries: the ids travel in the URL. */
const MAX_ARCHIVE_ITEMS = 100

/**
 * Downloads the selection. One file is streamed as itself; anything else (several
 * files, or any folder) comes back as a single zip, with folders included whole.
 */
export function downloadItems(items: readonly DownloadableItem[]): void {
  if (items.length === 1 && items[0].type !== "FOLDER") {
    triggerFileDownload(items[0].id, items[0].name)
    return
  }
  const picked = items.slice(0, MAX_ARCHIVE_ITEMS)
  const name = picked.length === 1 ? `${picked[0].name}.zip` : "Download.zip"
  const params = new URLSearchParams({ ids: picked.map((i) => i.id).join(","), name })
  const link = document.createElement("a")
  link.href = `/rawarchive?${params}`
  link.download = name
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
}

export function parseFilenameFromContentDisposition(disposition?: string | null, fallback = ""): string {
  if (!disposition) return fallback

  const utf8Match = disposition.match(/filename\*=UTF-8''([^;]+)/i)
  if (utf8Match) {
    return decodeURIComponent(utf8Match[1])
  }

  const asciiMatch = disposition.match(/filename="([^"]+)"/i)
  if (asciiMatch) {
    return asciiMatch[1]
  }

  return fallback
}

/** The most items the server changes in one call. */
const MAX_BULK = 200

/**
 * Runs a bulk mutation on all items, as many at a time as the server takes. `send`
 * returns the ones that failed. The rest are done even then, and the first
 * failure is thrown at the end.
 */
export async function inBulk(
  items: readonly { id: string }[],
  send: (ids: string[]) => Promise<readonly { message: string }[] | undefined>,
): Promise<void> {
  let failure: string | undefined
  for (let i = 0; i < items.length; i += MAX_BULK) {
    const failed = await send(items.slice(i, i + MAX_BULK).map((item) => item.id))
    failure ??= failed?.[0]?.message
  }
  if (failure !== undefined) throw new Error(failure)
}
