import { useEffect, useState } from "react"
import { useMutation } from "@apollo/client/react"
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
import {
  REMOVE_STORAGE_BACKEND,
  REMOVE_STORAGE_BACKEND_ANYWAY,
} from "./backendQueries"
import { StepList } from "./SetupSteps"
import { isRemoving, nameOf, type BackendNode } from "./types"

function Things({ title, items }: { title: string; items: string[] }) {
  if (items.length === 0) return null
  return (
    <section className="flex flex-col gap-1.5 text-sm">
      <h3 className="font-medium">{title}</h3>
      <ul className="list-disc space-y-1 pl-5 break-words text-muted-foreground">
        {items.map((item) => (
          <li key={item}>{item}</li>
        ))}
      </ul>
    </section>
  )
}

/** Asks before a storage backend is removed, and then shows how far that is. */
export function RemoveBackendDialog({
  backend,
  onClose,
}: {
  /** Undefined once it is gone. */
  backend?: BackendNode
  onClose: () => void
}) {
  const refetch = {
    refetchQueries: ["StorageBackends"],
    awaitRefetchQueries: true,
  }
  const [remove, removing] = useMutation(REMOVE_STORAGE_BACKEND, refetch)
  const [removeAnyway, forgetting] = useMutation(
    REMOVE_STORAGE_BACKEND_ANYWAY,
    refetch
  )
  const busy = removing.loading || forgetting.loading
  const [last, setLast] = useState(backend)
  const [giveUp, setGiveUp] = useState(false)
  const [error, setError] = useState<string | null>(null)

  if (backend && backend !== last) setLast(backend)
  // Somebody else can have removed it before this was opened.
  useEffect(() => {
    if (!last) onClose()
  }, [last, onClose])
  if (!last) return null

  const gone = !backend
  const failed = backend?.state === "DEPROVISIONING_FAILED"
  const started = backend && isRemoving(backend)
  const name = nameOf(last)

  const run = async (action: () => Promise<unknown>) => {
    setError(null)
    try {
      await action()
    } catch (err) {
      setError(errorMessage(err))
    }
  }
  const variables = { id: last.id }

  let title = `Remove ${name}?`
  let description =
    "The server forgets it and its settings. That only works while no files are in it."
  if (gone) {
    title = `${name} is removed`
    description = "The server doesn't know it anymore."
  } else if (giveUp) {
    title = `Remove ${name} anyway?`
    description =
      "The server forgets it, and can't clean up after that. You have to delete the rest yourself."
  } else if (started) {
    title = `Removing ${name}`
    description = failed
      ? "A step didn't work. Try it again, or remove the storage anyway."
      : "This goes on if you close the window. You can open it again from the list."
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <div className={dialogLayout.body}>
          {started && !giveUp ? (
            <StepList backend={backend} steps={backend.teardown} />
          ) : (
            <>
              {!gone && (
                <Things
                  title={giveUp ? "Left for you to delete" : "What is deleted"}
                  items={last.leaves}
                />
              )}
              {gone && giveUp && (
                <Things title="Left for you to delete" items={last.leaves} />
              )}
              <Things title="What stays" items={last.stays} />
            </>
          )}
        </div>
        {error && <p className={dialogLayout.error}>{error}</p>}
        <DialogFooter className={dialogLayout.footer}>
          {gone ? (
            <Button onClick={onClose}>Done</Button>
          ) : giveUp ? (
            <>
              <Button
                variant="outline"
                onClick={() => setGiveUp(false)}
                disabled={busy}
              >
                Back
              </Button>
              <Button
                variant="destructive"
                onClick={() => run(() => removeAnyway({ variables }))}
                disabled={busy}
              >
                {busy && <Spinner />}
                Remove anyway
              </Button>
            </>
          ) : started ? (
            <>
              {failed && (
                <Button variant="destructive" onClick={() => setGiveUp(true)}>
                  Remove anyway
                </Button>
              )}
              <Button variant="outline" onClick={onClose}>
                Close
              </Button>
            </>
          ) : (
            <>
              <Button variant="outline" onClick={onClose} disabled={busy}>
                Cancel
              </Button>
              <Button
                variant="destructive"
                onClick={() => run(() => remove({ variables }))}
                disabled={busy}
              >
                {busy && <Spinner />}
                Remove
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
