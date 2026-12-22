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
