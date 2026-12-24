import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { ArrowDown, ArrowUp, CircleAlertIcon, Pencil, Plus, ShieldAlert, ShieldCheck, Trash2 } from "lucide-react"
import { ConfidentialityBadge, type Tag } from "@/components/custom/ConfidentialityBadge"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { CONFIDENTIALITY_TAGS } from "@/lib/confidentiality"
import { errorMessage } from "@/lib/errors"
import { TagDialog } from "./TagDialog"
import { DELETE_TAG, ORDER_TAGS } from "./tagQueries"

/** The organization's confidentiality tags, in order. */
export default function AdminConfidentialityView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Confidentiality", icon: ShieldAlert },
  ])
  const { data, loading, error, refetch } = useQuery(CONFIDENTIALITY_TAGS, { fetchPolicy: "cache-and-network" })
  const [orderTags, { loading: moving }] = useMutation(ORDER_TAGS)
  const [deleteTag] = useMutation(DELETE_TAG)
  const [edited, setEdited] = useState<Tag | "new" | null>(null)
  const [deleted, setDeleted] = useState<Tag | null>(null)
  const [moveError, setMoveError] = useState<string | null>(null)
  const tags = data?.confidentialityTags ?? []

  const move = async (index: number, by: 1 | -1) => {
    const ids = tags.map((t) => t.id)
    ;[ids[index], ids[index + by]] = [ids[index + by], ids[index]]
    setMoveError(null)
    try {
      await orderTags({ variables: { ids } })
    } catch (err) {
      setMoveError(errorMessage(err))
    }
    await refetch()
  }
  const add = (
    <Button onClick={() => setEdited("new")}>
      <Plus className="size-4" />
      New tag
    </Button>
  )

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-auto">
      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView icon={CircleAlertIcon} variant="error" title="Couldn't load the tags" description={error.message} />
      ) : tags.length === 0 ? (
        <PlaceholderView
          icon={ShieldAlert}
          title="No tags yet"
          description="Tags such as “Internal” or “Secret” tell people how to treat a file. They inform and don't block anything."
          action={add}
        />
      ) : (
        <div className="flex w-full max-w-3xl flex-col gap-4 p-2">
          <div className="flex items-start justify-between gap-4">
            <p className="text-sm text-muted-foreground">
              The least confidential tag is on top. A folder passes its tag on to everything inside, and the more confidential one counts. Tags inform
              and don't block anything.
            </p>
            {add}
          </div>
          {moveError && <p className="text-sm font-medium text-destructive">{moveError}</p>}
          <ol className="divide-y rounded-2xl border">
            {tags.map((tag, i) => (
              <li key={tag.id} className="flex items-center gap-3 px-4 py-3">
                <ConfidentialityBadge tag={tag} className="shrink-0" />
                <span className="min-w-0 flex-1 text-sm break-words text-muted-foreground">{tag.description}</span>
                <div className="flex shrink-0">
                  <Button variant="ghost" size="icon" title="Less confidential" aria-label={`Make ${tag.name} less confidential`} disabled={i === 0 || moving} onClick={() => move(i, -1)}>
                    <ArrowUp className="size-4" />
                  </Button>
                  <Button variant="ghost" size="icon" title="More confidential" aria-label={`Make ${tag.name} more confidential`} disabled={i === tags.length - 1 || moving} onClick={() => move(i, 1)}>
                    <ArrowDown className="size-4" />
                  </Button>
                  <Button variant="ghost" size="icon" title="Edit" aria-label={`Edit ${tag.name}`} onClick={() => setEdited(tag)}>
                    <Pencil className="size-4" />
                  </Button>
                  <Button variant="ghost" size="icon" title="Delete" aria-label={`Delete ${tag.name}`} onClick={() => setDeleted(tag)}>
                    <Trash2 className="size-4 text-destructive" />
                  </Button>
                </div>
              </li>
            ))}
          </ol>
        </div>
      )}

      {edited && <TagDialog tag={edited === "new" ? null : edited} onClose={() => setEdited(null)} onSaved={() => void refetch()} />}
      <ConfirmModal
        isOpen={!!deleted}
        onClose={() => setDeleted(null)}
        onConfirm={async () => {
          await deleteTag({ variables: { id: deleted!.id } })
          await refetch()
        }}
        title={`Delete the tag “${deleted?.name}”?`}
        description="It is taken off every file and folder that has it. This can't be undone."
        confirmLabel="Delete tag"
        destructive
      />
    </div>
  )
}
