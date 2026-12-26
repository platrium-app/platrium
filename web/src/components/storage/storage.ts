import { formatBytes } from "@/lib/format"

/** How much a drive holds, as the server tells it. */
export interface DriveStorage {
  storageUsed: unknown
  versionsUsed: unknown
  storageQuota?: unknown
  countsVersions: boolean
}

/** The same as numbers, and what they mean together. */
export function readStorage(s: DriveStorage) {
  const files = Number(s.storageUsed)
  const versions = Number(s.versionsUsed)
  const limit = s.storageQuota == null ? null : Number(s.storageQuota)
  /** What counts toward the limit. */
  const counted = files + (s.countsVersions ? versions : 0)
  const percent = limit === null ? null : Math.round((counted / limit) * 100)
  return { files, versions, limit, counted, percent }
}

/** Up to here a drive is green, and then yellow. Above that it is red. */
const GREEN_UP_TO = 50
const YELLOW_UP_TO = 75

export function storageColor(percent: number): string {
  if (percent <= GREEN_UP_TO) return "text-emerald-500"
  if (percent <= YELLOW_UP_TO) return "text-amber-500"
  return "text-red-500"
}

/** "6 GB of 10 GB used (60%), and 1 GB in old versions". */
export function storageText(s: DriveStorage): string {
  const { counted, versions, limit, percent } = readStorage(s)
  const used =
    limit === null
      ? `${formatBytes(counted)} used`
      : `${formatBytes(counted)} of ${formatBytes(limit)} used (${percent}%)`
  if (versions === 0) return used
  return s.countsVersions
    ? `${used}, ${formatBytes(versions)} of it in old versions`
    : `${used}, and ${formatBytes(versions)} in old versions`
}
