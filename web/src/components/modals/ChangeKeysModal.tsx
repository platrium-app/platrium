import { useState, type FormEvent, type ReactNode } from "react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { FormFields } from "@/components/server-form/FormFields"
import {
  startValues,
  toInput,
  type FieldNode,
} from "@/components/server-form/values"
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

/** Asks for new keys. If they don't work, it stays open and says why. */
export function ChangeKeysModal({
  of,
  description,
  fields,
  onSave,
  onClose,
}: {
  /** Whose keys they are. */
  of: string
  description: ReactNode
  fields: FieldNode[]
  onSave: (keys: ReturnType<typeof toInput>) => Promise<unknown>
  onClose: () => void
}) {
  const [values, setValues] = useState(() => startValues(fields))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await onSave(toInput(fields, values))
      onClose()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">
            Change keys of {of}
          </DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>
            <FormFields
              fields={fields}
              values={values}
              onChange={setValues}
              disabled={busy}
            />
          </div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button
              type="button"
              variant="outline"
              onClick={onClose}
              disabled={busy}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={busy}>
              {busy && <Spinner />}
              Test and save
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
