import { useState, type FormEvent, type ReactNode } from "react"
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
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"

/** The frame of a form in a dialog: it saves, closes itself, and shows what went wrong. */
export function FormDialog({
  title,
  description,
  submitLabel = "Save changes",
  canSubmit = true,
  onSubmit,
  onClose,
  children,
}: {
  title: string
  description: string
  submitLabel?: string
  canSubmit?: boolean
  onSubmit: () => Promise<unknown>
  onClose: () => void
  /** The fields, which are told whether it is saving. */
  children: (saving: boolean) => ReactNode
}) {
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    setSaving(true)
    try {
      await onSubmit()
      onClose()
    } catch (err) {
      setError(errorMessage(err))
      setSaving(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !saving && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>{children(saving)}</div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button type="button" variant="outline" onClick={onClose} disabled={saving}>
              Cancel
            </Button>
            <Button type="submit" disabled={saving || !canSubmit}>
              {saving && <Spinner className="mr-2 size-4" />}
              {submitLabel}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
