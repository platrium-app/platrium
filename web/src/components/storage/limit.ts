import { formatBytes } from "@/lib/format"

/** What a storage limit can be. Only drives have a default that they can follow. */
export type LimitKind = "DEFAULT" | "CUSTOM" | "UNLIMITED"

export const UNITS = { MB: 1024 ** 2, GB: 1024 ** 3, TB: 1024 ** 4 }
export type Unit = keyof typeof UNITS

/** A limit while somebody edits it. */
export interface LimitDraft {
  kind: LimitKind
  /** The size as it was typed. */
  amount: string
  unit: Unit
}

/** The draft for a limit from the server. Null means unlimited. */
export function draftOf(bytes: unknown, kind?: LimitKind): LimitDraft {
  if (bytes == null) return { kind: kind ?? "UNLIMITED", amount: "", unit: "GB" }
  const size = Number(bytes)
  const whole = (["TB", "GB"] as const).find(
    (u) => size >= UNITS[u] && Number.isInteger((size / UNITS[u]) * 100)
  )
  const unit = whole ?? "MB"
  return {
    kind: kind ?? "CUSTOM",
    amount: String(Number((size / UNITS[unit]).toFixed(2))),
    unit,
  }
}

/** The limit in bytes, or null if there is no size of its own. */
export function bytesOf({ kind, amount, unit }: LimitDraft): number | null {
  return kind === "CUSTOM" ? Math.round(Number(amount) * UNITS[unit]) : null
}

export function limitText(bytes: unknown): string {
  return bytes == null ? "Unlimited" : formatBytes(Number(bytes))
}
