/** "1.2 MB". */
export function formatBytes(bytes: number): string {
  if (bytes <= 0) return "0 B"
  const sizes = ["B", "KB", "MB", "GB", "TB", "PB"]
  const i = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    sizes.length - 1
  )
  return `${parseFloat((bytes / Math.pow(1024, i)).toFixed(1))} ${sizes[i]}`
}

/** A date from the server as a local date and time, such as "Dec 22, 2026, 4:05 PM". */
export function formatDateTime(value: unknown): string {
  const date = new Date(typeof value === "string" ? value : NaN)
  if (isNaN(date.getTime())) return "Unknown"
  return date.toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  })
}

/** "5 minutes ago", or the date if that was more than a week ago. */
export function formatAgo(value: unknown): string {
  const date = new Date(typeof value === "string" ? value : NaN)
  const seconds = (Date.now() - date.getTime()) / 1000
  if (isNaN(seconds)) return ""
  if (seconds < 60) return "just now"
  const format = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" })
  if (seconds < 3600) return format.format(-Math.floor(seconds / 60), "minute")
  if (seconds < 86_400) return format.format(-Math.floor(seconds / 3600), "hour")
  if (seconds < 7 * 86_400) return format.format(-Math.floor(seconds / 86_400), "day")
  return `on ${date.toLocaleDateString(undefined, { dateStyle: "medium" })}`
}

/** Only the day, for things where the time says nothing. */
export function formatDate(value: unknown): string {
  return new Date(String(value)).toLocaleDateString(undefined, { dateStyle: "medium" })
}
