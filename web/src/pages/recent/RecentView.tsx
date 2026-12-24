import { useQuery } from "@apollo/client/react"
import { AlertTriangle, Clock } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { useLiveUpdates } from "@/contexts/LiveUpdatesContext"
import { formatAgo } from "@/lib/format"
import { toItemNode } from "../folder/itemNode"
import { ItemLines, type ItemLine } from "./ItemLines"
import { RECENT_FILES } from "./recentQueries"

const PAGE_SIZE = 50

/** The files the user opened or edited, the latest first. */
export default function RecentView() {
  useSetBreadcrumbs([{ label: "Recent", icon: Clock }])
  const { data, loading, error, fetchMore, refetch } = useQuery(RECENT_FILES, {
    variables: { first: PAGE_SIZE },
    fetchPolicy: "cache-and-network",
  })
  const edges = data?.recentFiles.edges ?? []
  const page = data?.recentFiles.pageInfo
  useLiveUpdates((changes) => {
    if (changes === "anything" || changes.some((c) => edges.some((e) => e.node.file.id === c.id))) void refetch()
  })

  if (loading && !data) {
    return (
      <div className="flex flex-1 items-center justify-center">
        <Spinner className="size-6 text-muted-foreground" />
      </div>
    )
  }
  if (error && !data) {
    return <PlaceholderView icon={AlertTriangle} variant="error" title="Couldn't load your recent files" description={error.message} />
  }
  if (edges.length === 0) {
    return <PlaceholderView icon={Clock} title="Nothing here yet" description="Files you open or edit will appear here. Only you can see this list." />
  }

  const groups = byDay(edges.map(({ node }) => ({ at: new Date(node.at as string), line: { item: toItemNode(node.file), note: `You ${node.edited ? "edited" : "opened"} it ${formatAgo(node.at)}` } })))
  return (
    <div className="flex w-full flex-1 flex-col gap-6 overflow-auto p-2">
      {groups.map(({ title, lines }) => (
        <section key={title}>
          <h2 className="px-3 pb-1 text-xs font-medium text-muted-foreground">{title}</h2>
          <ItemLines lines={lines} onChanged={() => void refetch()} />
        </section>
      ))}
      {page?.hasNextPage && (
        <Button variant="outline" className="self-center" onClick={() => void fetchMore({ variables: { after: page.endCursor } })}>
          Show more
        </Button>
      )}
    </div>
  )
}

function byDay(entries: { at: Date; line: ItemLine }[]) {
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const daysAgo = (days: number) => new Date(today.getFullYear(), today.getMonth(), today.getDate() - days)
  const groups: { title: string; lines: ItemLine[] }[] = []
  for (const { at, line } of entries) {
    const title = at >= today ? "Today" : at >= daysAgo(1) ? "Yesterday" : at >= daysAgo(7) ? "Last 7 days" : "Earlier"
    if (groups.at(-1)?.title !== title) groups.push({ title, lines: [] })
    groups.at(-1)!.lines.push(line)
  }
  return groups
}
