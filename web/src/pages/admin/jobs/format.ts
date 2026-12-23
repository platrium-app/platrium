// Dates arrive as ISO strings; the generated types don't say so.

export function dateText(value: unknown): string {
  return new Date(String(value)).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  })
}

/** Without the year, for a table. */
export function shortDateText(value: unknown): string {
  return new Date(String(value)).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  })
}

/** How long something took: "under a second", "42 s", "3 min 5 s", "2 h 10 min". */
export function durationText(from: unknown, to: unknown): string {
  const ms = Date.parse(String(to)) - Date.parse(String(from))
  if (ms < 1_000) return "under a second"
  const s = Math.round(ms / 1_000)
  if (s < 60) return `${s} s`
  if (s < 3_600) return `${Math.floor(s / 60)} min ${s % 60} s`
  return `${Math.floor(s / 3_600)} h ${Math.floor((s % 3_600) / 60)} min`
}

export function intervalText(seconds: number): string {
  const units = [
    ["day", 86_400],
    ["hour", 3_600],
    ["minute", 60],
  ] as const
  for (const [unit, size] of units) {
    if (seconds % size === 0) {
      const n = seconds / size
      return n === 1 ? `Every ${unit}` : `Every ${n} ${unit}s`
    }
  }
  return `Every ${seconds} seconds`
}
