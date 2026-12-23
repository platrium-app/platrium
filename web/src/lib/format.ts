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
