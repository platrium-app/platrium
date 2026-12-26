import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { graphql } from "@/graphql"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { hasCapability } from "@/lib/capabilities"
import { CONFIDENTIALITY_TAGS } from "@/lib/confidentiality"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import type { DriveItemNode } from "@/pages/folder/FolderViewTypes"
import { ItemName } from "@/components/custom/ItemName"

const SET_CONFIDENTIALITY = graphql(`
  mutation SetConfidentiality($itemId: ID!, $tagId: ID) {
    setConfidentiality(itemId: $itemId, tagId: $tagId) {
      id
      confidentiality {
        id
        name
        description
        color
      }
      ownConfidentiality {
        id
      }
    }
  }
`)

/** Chooses how confidential a file, folder or drive is. Closed while `item` is null. */
export function ConfidentialityModal({
  item,
  onClose,
  onSuccess,
}: {
  item: DriveItemNode | null
  onClose: () => void
  onSuccess?: () => void
}) {
  return (
    <Dialog open={!!item} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        {item && <Choose item={item} onClose={onClose} onSuccess={onSuccess} />}
      </DialogContent>
    </Dialog>
  )
}

function Choose({ item, onClose, onSuccess }: { item: DriveItemNode; onClose: () => void; onSuccess?: () => void }) {
  const { data, loading, error: loadError } = useQuery(CONFIDENTIALITY_TAGS, { fetchPolicy: "cache-and-network" })
  const [setTag, { loading: saving }] = useMutation(SET_CONFIDENTIALITY)
  const own = item.ownTagId ?? null
  const [chosen, setChosen] = useState<string | null>(own)
  const [error, setError] = useState<string | null>(null)

  const tags = data?.confidentialityTags ?? []
  const level = (id: string | null | undefined) => tags.findIndex((t) => t.id === id)
  const canLower = hasCapability(item.capabilities, "MANAGE")
  // More than its own tag says, so it comes from a folder above.
  const inherited = level(item.confidentiality?.id) > level(own) ? item.confidentiality : null
  const options = [{ id: null, name: "None", description: "" }, ...tags]

  const save = async () => {
    if (chosen === own) return onClose()
    setError(null)
    try {
      await setTag({ variables: { itemId: item.id, tagId: chosen } })
      onClose()
      onSuccess?.()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <>
      <DialogHeader className={dialogLayout.header}>
        <DialogTitle className="pr-8 break-words">Confidentiality of “<ItemName name={item.name} type={item.type} />”</DialogTitle>
        <DialogDescription>
          {item.type === "FOLDER" ? "Everything inside is at least as confidential." : "Tells others how to treat this file."}
        </DialogDescription>
      </DialogHeader>
      <div className={dialogLayout.body}>
        {inherited && (
          <p className="flex flex-wrap items-center gap-2 rounded-xl bg-muted/60 px-4 py-3 text-sm">
            Counts as <ConfidentialityBadge tag={inherited} /> because of the folder it is in.
          </p>
        )}
        {loading && !data ? (
          <Spinner className="mx-auto my-6 size-6 text-muted-foreground" />
        ) : (
          <div role="radiogroup" className="flex flex-col gap-1">
            {options.map((tag) => {
              const refused = !canLower && level(tag.id) < level(own)
              return (
                <button
                  key={tag.id ?? "none"}
                  type="button"
                  role="radio"
                  aria-checked={chosen === tag.id}
                  disabled={refused || saving}
                  onClick={() => setChosen(tag.id)}
                  className={cn(
                    "flex items-center gap-3 rounded-xl border px-4 py-3 text-left text-sm transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50",
                    chosen === tag.id ? "border-primary bg-primary/10" : "border-transparent hover:bg-muted/60"
                  )}
                >
                  {"color" in tag ? <ConfidentialityBadge tag={tag} /> : <span>None</span>}
                  <span className="min-w-0 flex-1 text-xs text-muted-foreground">{tag.description}</span>
                </button>
              )
            })}
          </div>
        )}
        {!canLower && level(own) >= 0 && (
          <p className="text-xs text-muted-foreground">Only someone who manages this item can make it less confidential.</p>
        )}
      </div>
      {(error || loadError) && <p className={dialogLayout.error}>{error ?? errorMessage(loadError)}</p>}
      <DialogFooter className={dialogLayout.footer}>
        <Button variant="outline" onClick={onClose} disabled={saving}>
          Cancel
        </Button>
        <Button onClick={save} disabled={saving || !data}>
          {saving && <Spinner className="mr-2 size-4" />}
          Save
        </Button>
      </DialogFooter>
    </>
  )
}
