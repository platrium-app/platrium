import * as React from "react"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { splitFileName } from "@/lib/fileName"

export interface NamePromptModalProps {
  isOpen: boolean
  onClose: () => void
  onSubmit: (name: string) => Promise<void>
  title: string
  initialValue?: string
  fieldLabel?: string
  submitLabel?: string
  /** Whether submitting nothing is fine, which clears the name. */
  allowEmpty?: boolean
  /** The name is that of a file. Its extension isn't selected, and changing it takes a warning. */
  isFile?: boolean
}

export function NamePromptModal({ isOpen, title, ...form }: NamePromptModalProps) {
  return (
    <Dialog open={isOpen} onOpenChange={(open) => !open && form.onClose()}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>
        <NameForm {...form} />
      </DialogContent>
    </Dialog>
  )
}

/** Its own component, so that it starts afresh every time the dialog opens. */
function NameForm({
  onClose,
  onSubmit,
  initialValue = "",
  fieldLabel = "Name",
  submitLabel = "Save",
  allowEmpty,
  isFile,
}: Omit<NamePromptModalProps, "isOpen" | "title">) {
  const [value, setValue] = React.useState(initialValue)
  const [loading, setLoading] = React.useState(false)
  const [error, setError] = React.useState<string | null>(null)

  const [stem, extension] = isFile ? splitFileName(initialValue) : [initialValue, ""]
  const changesExtension = !!extension && splitFileName(value.trim())[1].toLowerCase() !== extension.toLowerCase()

  // What is likely to be typed over is selected when the dialog opens.
  const input = React.useRef<HTMLInputElement>(null)
  const selectUpTo = React.useRef(stem.length)
  React.useEffect(() => {
    input.current?.focus()
    input.current?.setSelectionRange(0, selectUpTo.current)
  }, [])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!allowEmpty && !value.trim()) {
      setError(`A name is required`)
      return
    }

    setLoading(true)
    setError(null)
    try {
      await onSubmit(value.trim())
      onClose()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setLoading(false)
    }
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-4 mt-2">
      <div className="flex flex-col gap-2">
        <Input
          ref={input}
          value={value}
          onChange={(e) => setValue(e.target.value)}
          placeholder={fieldLabel ? `Enter ${fieldLabel.toLowerCase()}...` : "Enter new name..."}
          disabled={loading}
        />
      </div>
      {error && <p className="text-sm font-medium text-destructive">{error}</p>}
      <DialogFooter className="mt-4">
        <Button type="button" variant="outline" onClick={onClose} disabled={loading}>
          Cancel
        </Button>
        <Button type="submit" variant={changesExtension ? "warning" : "default"} disabled={loading}>
          {loading && <Spinner className="mr-2 size-4" />}
          {changesExtension ? `Change Extension and ${submitLabel}` : submitLabel}
        </Button>
      </DialogFooter>
    </form>
  )
}
