import type { ReactNode } from "react"
import { Link } from "react-router-dom"
import { useQuery } from "@apollo/client/react"
import { Home } from "lucide-react"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { useLiveUpdates } from "@/contexts/LiveUpdatesContext"
import { errorMessage } from "@/lib/errors"
import { formatAgo } from "@/lib/format"
import { roleLabel } from "@/lib/roles"
import { toItemNode } from "./folder/itemNode"
import { ItemLines } from "./recent/ItemLines"
import { RECENT_FILES, RECENTLY_SHARED } from "./recent/recentQueries"

/** How many items each part shows. */
const SHOWN = 8

/** Where people start: what they worked on last, and what others shared with them. */
export default function HomeView() {
  useSetBreadcrumbs([{ label: "Home", icon: Home }])
  const recent = useQuery(RECENT_FILES, { variables: { first: SHOWN }, fetchPolicy: "cache-and-network" })
  const shared = useQuery(RECENTLY_SHARED, { variables: { first: SHOWN }, fetchPolicy: "cache-and-network" })
  const files = recent.data?.recentFiles.edges.slice(0, SHOWN).map((e) => e.node)
  const items = shared.data?.recentlyShared
  const reload = () => {
    void recent.refetch()
    void shared.refetch()
  }
  useLiveUpdates((changes) => {
    const shown = [...(files ?? []).map((f) => f.file.id), ...(items ?? []).map((s) => s.item.id)]
    if (changes === "anything" || changes.some((c) => shown.includes(c.id))) reload()
  })

  return (
    <div className="w-full flex-1 overflow-auto p-2">
      <div className="grid gap-8 lg:grid-cols-2">
        <Part title="Recent" all="/recent" error={recent.error} empty="Files you open or edit will appear here." count={files?.length}>
          <ItemLines
            lines={(files ?? []).map((f) => ({ item: toItemNode(f.file), note: `You ${f.edited ? "edited" : "opened"} it ${formatAgo(f.at)}` }))}
            onChanged={reload}
          />
        </Part>
        <Part title="Shared with me" all="/shared" error={shared.error} empty="Files and folders other people share with you will appear here." count={items?.length}>
          <ItemLines
            lines={(items ?? []).map((s) => ({ item: { ...toItemNode(s.item), sharedAs: roleLabel(s.role) }, note: `Shared ${formatAgo(s.sharedAt)}` }))}
            onChanged={reload}
          />
        </Part>
      </div>
    </div>
  )
}

function Part({
  title,
  all,
  empty,
  error,
  count,
  children,
}: {
  title: string
  all: string
  empty: string
  error?: unknown
  /** Undefined until it is loaded. */
  count?: number
  children: ReactNode
}) {
  return (
    <section className="min-w-0">
      <div className="flex items-baseline justify-between px-3 pb-2">
        <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
        {!!count && (
          <Link to={all} className="text-sm text-muted-foreground hover:text-foreground">
            See all
          </Link>
        )}
      </div>
      {count ? (
        children
      ) : count === 0 ? (
        <p className="px-3 text-sm text-muted-foreground">{empty}</p>
      ) : error ? (
        <p className="px-3 text-sm text-destructive">{errorMessage(error)}</p>
      ) : (
        <Spinner className="mx-3 my-4 size-5 text-muted-foreground" />
      )}
    </section>
  )
}
