import { MatchedName } from "@/components/search/MatchedName"
import { splitFileName } from "@/lib/fileName"

/** The name of a file, with its extension in the background, or of a folder. */
export function ItemName({
  name,
  type = "FILE",
  match,
}: {
  name: string
  type?: string
  /** What was searched for. Where it is in the name is marked. */
  match?: string
}) {
  const [stem, extension] = type === "FILE" ? splitFileName(name) : [name, ""]
  if (match)
    return <MatchedName stem={stem} extension={extension} text={match} />
  return (
    <>
      {stem}
      {extension && <span className="text-muted-foreground">{extension}</span>}
    </>
  )
}
