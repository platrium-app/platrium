import { useState, type FormEvent } from "react"
import { useMutation } from "@apollo/client/react"
import { ColorPicker } from "@/components/custom/ColorPicker"
import type { Tag } from "@/components/custom/ConfidentialityBadge"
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
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import type { ItemColor } from "@/graphql/graphql"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { CREATE_TAG, UPDATE_TAG } from "./tagQueries"

/** Adds a tag, or edits one. */
export function TagDialog({ tag, onClose, onSaved }: { tag: Tag | null; onClose: () => void; onSaved: () => void }) {
  const [create, creating] = useMutation(CREATE_TAG)
  const [update, updating] = useMutation(UPDATE_TAG)
  const loading = creating.loading || updating.loading
  const [name, setName] = useState(tag?.name ?? "")
  const [description, setDescription] = useState(tag?.description ?? "")
  const [color, setColor] = useState<ItemColor>(tag?.color ?? "RED")
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    const input = { name, description, color }
    try {
      await (tag ? update({ variables: { id: tag.id, input } }) : create({ variables: { input } }))
      onSaved()
      onClose()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !loading && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle>{tag ? "Edit tag" : "New tag"}</DialogTitle>
          <DialogDescription>Everyone in your organization sees it on files and folders.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>
            <div className="flex flex-col gap-2">
              <Label htmlFor="tag-name">Name</Label>
              <Input id="tag-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} placeholder="Internal" disabled={loading} required autoFocus />
            </div>
            <div className="flex flex-col gap-2">
              <Label htmlFor="tag-description">What it means (optional)</Label>
              <Textarea
                id="tag-description"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                maxLength={1000}
                placeholder="Only for people who work here"
                disabled={loading}
              />
            </div>
            <div className="flex flex-col gap-2">
              <Label>Color</Label>
              <ColorPicker value={color} onChange={setColor} disabled={loading} />
            </div>
          </div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button type="button" variant="outline" onClick={onClose} disabled={loading}>
              Cancel
            </Button>
            <Button type="submit" disabled={loading}>
              {loading && <Spinner className="mr-2 size-4" />}
              {tag ? "Save changes" : "Add tag"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
