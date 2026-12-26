import { useState, type FormEvent } from "react"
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
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Stepper } from "@/components/ui/stepper"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import {
  ADD_STORAGE_BACKEND,
  RECONFIGURE_STORAGE_BACKEND,
  USE_STORAGE_BACKEND_FOR_NEW_FILES,
} from "./backendQueries"
import { SetupSteps } from "./SetupSteps"
import { StorageFields } from "./StorageFields"
import {
  currentStep,
  inSetup,
  startValues,
  toInput,
  type BackendNode,
  type BackendType,
  type Values,
} from "./types"

const PAGES = ["Kind of storage", "Settings", "Setup"]

/** One of a few things to choose from, with room to say what it means. */
function Option({
  name,
  title,
  description,
  checked,
  onSelect,
  disabled,
}: {
  name: string
  title: string
  description: string
  checked: boolean
  onSelect: () => void
  disabled?: boolean
}) {
  return (
    <label className="flex cursor-pointer flex-col gap-1 rounded-lg border p-3 transition-colors focus-within:ring-3 focus-within:ring-ring/50 hover:bg-muted/50 has-checked:border-primary has-checked:bg-primary/5">
      <input
        type="radio"
        name={name}
        className="sr-only"
        checked={checked}
        onChange={onSelect}
        disabled={disabled}
      />
      <span className="text-sm font-medium">{title}</span>
      <span className="text-xs text-muted-foreground">{description}</span>
    </label>
  )
}

/**
 * Adds a storage backend, or goes on with one that isn't set up yet. What it asks for
 * and which steps there are comes from the server, so it can draw any type of storage.
 */
export function SetupWizard({
  types,
  backend,
  onAdded,
  onClose,
}: {
  types: BackendType[]
  /** The one that is being set up; omitted until it was added. */
  backend?: BackendNode
  onAdded: (id: string) => void
  onClose: () => void
}) {
  const refetch = {
    refetchQueries: ["StorageBackends"],
    awaitRefetchQueries: true,
  }
  const [add, adding] = useMutation(ADD_STORAGE_BACKEND, refetch)
  const [reconfigure, saving] = useMutation(RECONFIGURE_STORAGE_BACKEND, refetch)
  const [use, using] = useMutation(USE_STORAGE_BACKEND_FOR_NEW_FILES, refetch)
  const busy = adding.loading || saving.loading || using.loading

  const [page, setPage] = useState(backend ? 2 : 0)
  const [typeId, setTypeId] = useState(backend?.type ?? types[0]?.id)
  const type = types.find((t) => t.id === typeId)
  const [name, setName] = useState(backend?.name ?? "")
  const [values, setValues] = useState<Values>(() =>
    startValues(type?.fields ?? [], backend?.settings)
  )
  const [byHand, setByHand] = useState(backend?.byHand ?? false)
  const [error, setError] = useState<string | null>(null)

  const chooseType = (next: BackendType) => {
    setTypeId(next.id)
    setValues(startValues(next.fields))
    setByHand(false)
  }

  const goTo = (next: number) => {
    setError(null)
    setPage(next)
  }

  const attempt = async (action: () => Promise<unknown>) => {
    setError(null)
    try {
      await action()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (page === 0) return goTo(1)
    void attempt(async () => {
      const settings = toInput(values)
      if (backend) {
        await reconfigure({ variables: { id: backend.id, settings, byHand } })
      } else {
        const { data } = await add({
          variables: { input: { name, type: typeId!, settings, byHand } },
        })
        if (data) onAdded(data.addStorageBackend.id)
      }
      setPage(2)
    })
  }

  const ready = backend && !inSetup(backend)
  const at = backend && currentStep(backend)?.state
  // While a step runs, nobody can change what it works with.
  const canGoBack =
    !busy &&
    (!backend || at === "FAILED" || at === "WAITING" || at === "BY_HAND")
  const theirSteps = type?.steps.filter((s) => s.byHand) ?? []

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-xl")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">
            {backend ? `Set up ${backend.name}` : "Add storage"}
          </DialogTitle>
          <DialogDescription>
            {page === 0
              ? "Choose what kind of storage to add."
              : page === 1
                ? type?.title
                : ready
                  ? "Everything is set up."
                  : at === "FAILED"
                    ? "A step didn't work. Try it again, or change the settings."
                    : at === "BY_HAND"
                      ? "Do what this step asks for. You can close the window and go on later."
                      : "This goes on if you close the window. You can open it again from the list."}
          </DialogDescription>
          <Stepper
            className="pt-3"
            steps={PAGES}
            current={ready ? PAGES.length : page}
            onStepChange={goTo}
            // Its type can't change any more once it was added.
            disabled={!canGoBack || ready || Boolean(backend)}
          />
        </DialogHeader>

        {page < 2 ? (
          <form onSubmit={submit} className={dialogLayout.form}>
            <div className={dialogLayout.body}>
              {page === 0 ? (
                types.map((t) => (
                  <Option
                    key={t.id}
                    name="storage-type"
                    title={t.title}
                    description={t.description}
                    checked={t.id === typeId}
                    onSelect={() => chooseType(t)}
                  />
                ))
              ) : (
                <>
                  {!backend && (
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="storage-name">Name</Label>
                      <Input
                        id="storage-name"
                        value={name}
                        onChange={(e) => setName(e.target.value)}
                        placeholder={type?.title}
                        maxLength={100}
                        autoComplete="off"
                        autoFocus
                        required
                        disabled={busy}
                      />
                      <p className="text-xs text-muted-foreground">
                        Only administrators see it.
                      </p>
                    </div>
                  )}
                  <StorageFields
                    fields={type?.fields ?? []}
                    values={values}
                    onChange={setValues}
                    secretsSet={backend?.secretsSet}
                    disabled={busy}
                  />
                  {type?.canSetUpByHand && (
                    <fieldset className="flex flex-col gap-2">
                      <legend className="pb-2 text-sm font-medium">
                        Who sets it up
                      </legend>
                      <Option
                        name="storage-by-hand"
                        title="Set it up for me"
                        description="The server does everything at the provider with the access you give it."
                        checked={!byHand}
                        onSelect={() => setByHand(false)}
                        disabled={busy}
                      />
                      <Option
                        name="storage-by-hand"
                        title="I'll do it myself"
                        description={`You get instructions for: ${theirSteps.map((s) => s.title).join("; ")}. The server does the rest.`}
                        checked={byHand}
                        onSelect={() => setByHand(true)}
                        disabled={busy}
                      />
                    </fieldset>
                  )}
                </>
              )}
            </div>
            {error && <p className={dialogLayout.error}>{error}</p>}
            <DialogFooter className={dialogLayout.footer}>
              <Button
                type="button"
                variant="outline"
                onClick={
                  page === 0 ? onClose : () => goTo(backend ? 2 : 0)
                }
                disabled={busy}
              >
                {page === 0 ? "Cancel" : "Back"}
              </Button>
              <Button type="submit" disabled={busy || !type}>
                {busy && <Spinner />}
                {page === 0 ? "Continue" : backend ? "Start again" : "Add"}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <>
            <div className={dialogLayout.body}>
              {backend ? (
                <>
                  <SetupSteps backend={backend} />
                  {ready && !backend.takesNewFiles && (
                    <p className="text-sm text-muted-foreground">
                      {backend.canStoreFiles
                        ? "New files still go where they went before. You can change that now or later. Files that are there already stay where they are."
                        : "New files can't go here, because this kind of storage stores nothing."}
                    </p>
                  )}
                </>
              ) : (
                <div className="flex justify-center py-8">
                  <Spinner className="size-6 text-muted-foreground" />
                </div>
              )}
            </div>
            {error && <p className={dialogLayout.error}>{error}</p>}
            <DialogFooter className={dialogLayout.footer}>
              {!ready && type && (
                <Button
                  variant="outline"
                  onClick={() => goTo(1)}
                  disabled={!canGoBack}
                >
                  Change the settings
                </Button>
              )}
              {ready &&
                backend.state === "CONNECTED" &&
                backend.canStoreFiles &&
                !backend.takesNewFiles && (
                  <Button
                    variant="outline"
                    disabled={busy}
                    onClick={() =>
                      attempt(async () => {
                        await use({ variables: { id: backend.id } })
                        onClose()
                      })
                    }
                  >
                    {busy && <Spinner />}
                    Use for new files
                  </Button>
                )}
              <Button
                variant={ready ? "default" : "outline"}
                onClick={onClose}
                disabled={busy}
              >
                {ready ? "Done" : "Close"}
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
