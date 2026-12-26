import { CopyButton } from "@/components/custom/CopyButton"
import type { Values } from "./values"

/** Puts what was typed in the place of its name in braces, once there is something. */
const fill = (code: string, values: Values) =>
  code.replace(
    /\{(\w+)\}/g,
    (hole, name: string) => values[name]?.trim() || hole
  )

/** What to do at a provider, with something to copy where that helps. */
export function Instructions({
  instructions,
  values = {},
}: {
  instructions: { text: string; code?: string | null }[]
  /** What stands for the names in braces. */
  values?: Values
}) {
  return (
    <ol className="flex flex-col gap-3">
      {instructions.map(({ text, code }, i) => {
        const filled = code && fill(code, values)
        return (
          <li key={i} className="flex flex-col gap-2 text-sm">
            {text}
            {filled && (
              <div className="flex items-start gap-2 rounded-lg border bg-muted/40 p-3">
                <pre className="max-h-48 min-w-0 flex-1 self-center overflow-y-auto font-mono text-xs break-all whitespace-pre-wrap">
                  {filled}
                </pre>
                <CopyButton text={filled} label="Copy this" />
              </div>
            )}
          </li>
        )
      })}
    </ol>
  )
}
