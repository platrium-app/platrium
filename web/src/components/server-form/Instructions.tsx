import { CopyButton } from "@/components/custom/CopyButton"
import { Tabs, TabsList, TabsPanel, TabsTab } from "@/components/ui/tabs"
import type { Values } from "./values"

interface Instruction {
  text: string
  code?: string | null
  /** The product that it is for. */
  for?: string | null
}

/** Puts what was typed in the place of its name in braces, once there is something. */
const fill = (code: string, values: Values) =>
  code.replace(
    /\{(\w+)\}/g,
    (hole, name: string) => values[name]?.trim() || hole
  )

function List({
  instructions,
  values,
}: {
  instructions: Instruction[]
  values: Values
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

/** What to do at a provider, with something to copy where that helps, and a tab for each product if they differ. */
export function Instructions({
  instructions,
  values = {},
}: {
  instructions: Instruction[]
  /** What stands for the names in braces. */
  values?: Values
}) {
  const products = [...new Set(instructions.flatMap((i) => i.for ?? []))]
  const list = (product?: string) => (
    <List
      instructions={instructions.filter((i) => !i.for || i.for === product)}
      values={values}
    />
  )
  if (products.length === 0) return list()
  return (
    <Tabs defaultValue={products[0]}>
      <TabsList aria-label="Product">
        {products.map((p) => (
          <TabsTab key={p} value={p}>
            {p}
          </TabsTab>
        ))}
      </TabsList>
      {products.map((p) => (
        <TabsPanel key={p} value={p}>
          {list(p)}
        </TabsPanel>
      ))}
    </Tabs>
  )
}
