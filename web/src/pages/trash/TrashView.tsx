import * as React from "react"
import { useSearchParams } from "react-router-dom"
import { useMutation, useQuery } from "@apollo/client/react"
import { AlertTriangle, RotateCcw, Trash2 } from "lucide-react"

import { ItemIcon } from "@/components/custom/ItemIcon"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import type { GetTrashQuery } from "@/graphql/graphql"
import { useLiveUpdates } from "@/contexts/LiveUpdatesContext"
import { errorMessage } from "@/lib/errors"
import { getFileIcon } from "@/lib/fileIcons"
import { inBulk } from "@/lib/utils"
import { GET_DRIVES } from "../drives/driveQueries"
import { DELETE_FOREVER, GET_TRASH, RESTORE_ITEMS } from "./trashQueries"
import { ItemName } from "@/components/custom/ItemName"

const PAGE_SIZE = 100

type TrashedNode = GetTrashQuery["trash"]["edges"][number]["node"]

// Dates arrive as ISO strings, which the generated types call unknown.
const formatDate = (iso: unknown) =>
  new Date(iso as string).toLocaleDateString(undefined, { dateStyle: "medium" })

/** Only some roles may delete for good; the rest can still restore. */
const canDelete = (nodes: TrashedNode[]) =>
  nodes.every((n) => n.item.myCapabilities.includes("DELETE"))

/** What was deleted from one drive, with a way to get it back. Every drive has its own trash. */
export default function TrashView() {
  useSetBreadcrumbs([{ label: "Trash", icon: Trash2 }])
  const [params, setParams] = useSearchParams()

  const drivesQuery = useQuery(GET_DRIVES)
  const drives = drivesQuery.data?.drives ?? []
  // The URL says which drive, so a reload or a link stays on it.
  const drive = drives.find((d) => d.id === params.get("drive")) ?? drives[0]

  if (drivesQuery.loading && !drivesQuery.data) return <Loading />
  if (drivesQuery.error || !drive) {
    return (
      <PlaceholderView
        icon={drivesQuery.error ? AlertTriangle : Trash2}
        variant={drivesQuery.error ? "error" : "default"}
        title={
          drivesQuery.error ? "Couldn't load your drives" : "No drives yet"
        }
        description={drivesQuery.error && errorMessage(drivesQuery.error)}
      />
    )
  }

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      {drives.length > 1 && (
        <div className="flex h-12 shrink-0 items-center gap-2 pb-2">
          <Select
            value={drive.id}
            onValueChange={(id) =>
              id && setParams({ drive: id }, { replace: true })
            }
            items={Object.fromEntries(drives.map((d) => [d.id, d.name]))}
          >
            <SelectTrigger aria-label="Drive" className="w-56">
              <SelectValue />
            </SelectTrigger>
            <SelectContent align="start" alignItemWithTrigger={false}>
              <SelectGroup>
                {drives.map((d) => (
                  <SelectItem key={d.id} value={d.id}>
                    {d.name}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>
      )}
      {/* Keyed, so a selection never carries over to another drive. */}
      <DriveTrash key={drive.id} driveId={drive.id} />
    </div>
  )
}

function Loading() {
  return (
    <div className="flex min-h-[50vh] w-full flex-1 items-center justify-center">
      <Spinner className="size-8 text-muted-foreground" />
    </div>
  )
}

function DriveTrash({ driveId }: { driveId: string }) {
  const [selected, setSelected] = React.useState<ReadonlySet<string>>(new Set())
  const [busy, setBusy] = React.useState(false)
  const [actionError, setActionError] = React.useState<string | null>(null)
  // What to delete for good once the user confirmed it.
  const [deleting, setDeleting] = React.useState<TrashedNode[]>([])
  // Apart from the list, which stays as it is while the dialog fades out.
  const [confirming, setConfirming] = React.useState(false)
  const askToDelete = (targets: TrashedNode[]) => {
    setDeleting(targets)
    setConfirming(true)
  }

  const { data, loading, error, fetchMore, refetch } = useQuery(GET_TRASH, {
    variables: { driveId, first: PAGE_SIZE },
    fetchPolicy: "cache-and-network",
  })
  const [restoreItems] = useMutation(RESTORE_ITEMS, {
    // Folders listed earlier don't have it yet.
    update: (cache) => void cache.evict({ fieldName: "folderContents" }),
  })

  const [deleteForever] = useMutation(DELETE_FOREVER)

  // The list is shown whole, so keep reading pages until there are no more.
  const nextCursor = data?.trash.pageInfo.hasNextPage
    ? data.trash.pageInfo.endCursor
    : null
  React.useEffect(() => {
    if (nextCursor) fetchMore({ variables: { after: nextCursor } })
  }, [nextCursor, fetchMore])

  useLiveUpdates((changes) => {
    if (changes === "anything" || changes.some((c) => c.rootId === driveId)) refetch()
  })

  const nodes = React.useMemo(
    () =>
      (data?.trash.edges ?? [])
        .map((e) => e.node)
        .sort((a, b) =>
          (b.trashedAt as string).localeCompare(a.trashedAt as string)
        ),
    [data]
  )
  const chosen = nodes.filter((n) => selected.has(n.item.id))

  const restore = async (targets: TrashedNode[]) => {
    setBusy(true)
    setActionError(null)
    try {
      await inBulk(
        targets.map((t) => t.item),
        async (ids) =>
          (await restoreItems({ variables: { ids } })).data?.restoreItems
      )
    } catch (err) {
      setActionError(errorMessage(err))
    } finally {
      setBusy(false)
      setSelected(new Set())
      refetch()
    }
  }

  const confirmDelete = async () => {
    try {
      await inBulk(
        deleting.map((t) => t.item),
        async (ids) =>
          (await deleteForever({ variables: { ids } })).data?.deleteForever
      )
    } finally {
      refetch() // some may be gone even if one failed
    }
  }

  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (!next.delete(id)) next.add(id)
      return next
    })

  if (loading && !data) return <Loading />
  if (error && !data) {
    return (
      <PlaceholderView
        icon={AlertTriangle}
        variant="error"
        title="Couldn't load the trash"
        description={errorMessage(error)}
      />
    )
  }
  if (nodes.length === 0) {
    return (
      <PlaceholderView
        icon={Trash2}
        title="The trash is empty"
        description="Files and folders deleted from this drive appear here."
      />
    )
  }

  return (
    <>
      <div className="flex h-12 shrink-0 items-center gap-3 pb-2">
        <Button
          variant="outline"
          disabled={chosen.length === 0 || busy}
          onClick={() => restore(chosen)}
        >
          {busy ? (
            <Spinner className="size-4" />
          ) : (
            <RotateCcw className="size-4" />
          )}
          <span>Restore</span>
        </Button>
        {chosen.length > 0 && canDelete(chosen) && (
          <Button
            variant="ghost"
            className="text-destructive hover:text-destructive"
            disabled={busy}
            onClick={() => askToDelete(chosen)}
          >
            <Trash2 className="size-4" />
            <span>Delete Forever</span>
          </Button>
        )}
        {chosen.length > 0 && (
          <span className="text-xs text-muted-foreground">
            {chosen.length} selected
          </span>
        )}
        {actionError && (
          <p role="alert" className="truncate text-sm text-destructive">
            {actionError}
          </p>
        )}
      </div>

      <div className="min-h-0 flex-1 overflow-auto">
        <table className="w-full table-fixed text-sm">
          <thead className="sticky top-0 z-10 bg-background text-left text-muted-foreground">
            <tr className="border-b">
              <th className="w-10 px-3 py-3">
                <Checkbox
                  aria-label="Select everything"
                  checked={chosen.length === nodes.length}
                  onCheckedChange={(on) =>
                    setSelected(new Set(on ? nodes.map((n) => n.item.id) : []))
                  }
                />
              </th>
              <th className="px-2 py-3 font-medium">Name</th>
              <th className="hidden w-36 px-2 py-3 font-medium sm:table-cell">
                Deleted
              </th>
              <th className="hidden w-44 px-2 py-3 font-medium md:table-cell">
                Permanently deleted on
              </th>
              <th className="w-24" />
            </tr>
          </thead>
          <tbody>
            {nodes.map((node) => (
              <tr
                key={node.item.id}
                className="border-b transition-colors hover:bg-muted/50"
              >
                <td className="px-3 py-3">
                  <Checkbox
                    aria-label={`Select ${node.item.name}`}
                    checked={selected.has(node.item.id)}
                    onCheckedChange={() => toggle(node.item.id)}
                  />
                </td>
                <td className="px-2 py-3">
                  <div className="flex items-center gap-2.5">
                    {node.item.type === "FOLDER" ? (
                      <ItemIcon
                        type="FOLDER"
                        color={"color" in node.item ? node.item.color : undefined}
                      />
                    ) : (
                      getFileIcon(
                        node.item.name,
                        "mimeType" in node.item
                          ? node.item.mimeType
                          : undefined,
                        "size-5 shrink-0"
                      )
                    )}
                    <span className="truncate">
                      <ItemName name={node.item.name} type={node.item.type} />
                    </span>
                  </div>
                </td>
                <td className="hidden px-2 py-3 text-xs text-muted-foreground sm:table-cell">
                  {formatDate(node.trashedAt)}
                </td>
                <td className="hidden px-2 py-3 text-xs text-muted-foreground md:table-cell">
                  {formatDate(node.purgeAfter)}
                </td>
                <td className="px-2 text-right">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-8"
                    title="Restore"
                    aria-label={`Restore ${node.item.name}`}
                    disabled={busy}
                    onClick={() => restore([node])}
                  >
                    <RotateCcw className="size-4 text-muted-foreground" />
                  </Button>
                  {canDelete([node]) && (
                    <Button
                      variant="ghost"
                      size="icon"
                      className="size-8"
                      title="Delete Forever"
                      aria-label={`Delete ${node.item.name} forever`}
                      disabled={busy}
                      onClick={() => askToDelete([node])}
                    >
                      <Trash2 className="size-4 text-destructive" />
                    </Button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <ConfirmModal
        isOpen={confirming}
        onClose={() => setConfirming(false)}
        onConfirm={confirmDelete}
        title={
          deleting.length === 1 ? (
            <>
              Delete “<ItemName name={deleting[0].item.name} type={deleting[0].item.type} />” forever?
            </>
          ) : (
            `Delete ${deleting.length} items forever?`
          )
        }
        description="This can't be undone. Everything inside a folder is deleted with it."
        confirmLabel="Delete Forever"
        destructive
      />
    </>
  )
}
