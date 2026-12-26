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
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { ADD_STORAGE_BACKEND, RECONFIGURE_STORAGE_BACKEND } from "./backendQueries"
import { GoodToKnow, SetupSteps } from "./SetupSteps"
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

/** What to say above the steps. */
function progress(backend: BackendNode): string {
  if (!inSetup(backend)) return "Everything is set up."
  switch (currentStep(backend)?.state) {
    case "FAILED":
      return "A step didn't work. Try it again, or change the settings."
    case "BY_HAND":
      return "Do what this step asks for. You can close the window and go on later."
    default:
      return "This goes on if you close the window. You can open it again from the list."
  }
}

/** Who does what has to be done at the provider. */
function WhoSetsUp({
  type,
  byHand,
  onChange,
  disabled,
}: {
  type: BackendType
  byHand: boolean
  onChange: (byHand: boolean) => void
  disabled: boolean
}) {
  const theirs = type.steps.filter((s) => s.byHand).map((s) => s.title)
  const options = [
    {
      value: "server",
      title: "Set it up for me",
      description: "The server does it with the access you give it.",
    },
    {
      value: "hand",
      title: "I'll do it myself",
      description: `You get instructions for: ${theirs.join("; ")}.`,
    },
  ]
  return (
    <FieldSet>
      <FieldLegend variant="label">Who sets it up</FieldLegend>
      <RadioGroup
        value={byHand ? "hand" : "server"}
        onValueChange={(v) => onChange(v === "hand")}
        disabled={disabled}
      >
        {options.map(({ value, title, description }) => (
          <Field key={value} orientation="horizontal">
            <RadioGroupItem value={value} id={`setup-${value}`} />
            <FieldContent>
              <FieldLabel htmlFor={`setup-${value}`}>{title}</FieldLabel>
              <FieldDescription className="text-xs">
                {description}
              </FieldDescription>
            </FieldContent>
          </Field>
        ))}
      </RadioGroup>
    </FieldSet>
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
  const busy = adding.loading || saving.loading

  // Either the settings are shown, or how the setup goes.
  const [editing, setEditing] = useState(!backend)
  const [typeId, setTypeId] = useState(backend?.type ?? types[0]?.id)
  const type = types.find((t) => t.id === typeId)
  const [name, setName] = useState("")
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

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    try {
      const settings = toInput(values)
      if (backend) {
        await reconfigure({ variables: { id: backend.id, settings, byHand } })
      } else {
        const { data } = await add({
          variables: { input: { name, type: typeId!, settings, byHand } },
        })
        if (data) onAdded(data.addStorageBackend.id)
      }
      setEditing(false)
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  const ready = backend && !inSetup(backend)
  const at = backend && currentStep(backend)?.state
  // While a step runs, nobody can change what it works with.
  const canEdit = at === "FAILED" || at === "WAITING" || at === "BY_HAND"

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">
            {!backend
              ? "Add storage"
              : editing
                ? "Change settings"
                : backend.name
                  ? `Setup of ${backend.name}`
                  : "Setup progress"}
          </DialogTitle>
          {!editing && backend && (
            <DialogDescription>{progress(backend)}</DialogDescription>
          )}
        </DialogHeader>

        {editing ? (
          <form onSubmit={submit} className={dialogLayout.form}>
            <div className={cn(dialogLayout.body, "gap-5")}>
              {!backend && (
                <>
                  <div className="flex flex-col gap-2">
                    <Label htmlFor="storage-type">Backend</Label>
                    <Select
                      value={typeId}
                      onValueChange={(id) => {
                        const next = types.find((t) => t.id === id)
                        if (next) chooseType(next)
                      }}
                      items={Object.fromEntries(
                        types.map((t) => [t.id, t.title])
                      )}
                      disabled={busy}
                    >
                      <SelectTrigger id="storage-type" className="w-full">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectGroup>
                          {types.map((t) => (
                            <SelectItem key={t.id} value={t.id}>
                              {t.title}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <p className="text-xs text-muted-foreground">
                      {type?.description}
                    </p>
                  </div>
                  <div className="flex flex-col gap-2">
                    <Label htmlFor="storage-name">
                      Name
                      <span className="font-normal text-muted-foreground">
                        (optional)
                      </span>
                    </Label>
                    <Input
                      id="storage-name"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      maxLength={100}
                      autoComplete="off"
                      disabled={busy}
                    />
                  </div>
                </>
              )}
              <StorageFields
                fields={type?.fields ?? []}
                values={values}
                onChange={setValues}
                secretsSet={backend?.secretsSet}
                disabled={busy}
              />
              {type?.canSetUpByHand && (
                <WhoSetsUp
                  type={type}
                  byHand={byHand}
                  onChange={setByHand}
                  disabled={busy}
                />
              )}
            </div>
            {error && <p className={dialogLayout.error}>{error}</p>}
            <DialogFooter className={dialogLayout.footer}>
              <Button
                type="button"
                variant="outline"
                onClick={backend ? () => setEditing(false) : onClose}
                disabled={busy}
              >
                {backend ? "Back" : "Cancel"}
              </Button>
              <Button type="submit" disabled={busy || !type}>
                {busy && <Spinner />}
                {backend ? "Save and start again" : "Add"}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <>
            <div className={dialogLayout.body}>
              {backend ? (
                <>
                  <SetupSteps backend={backend} />
                  {ready && <GoodToKnow backend={backend} />}
                </>
              ) : (
                <div className="flex justify-center py-8">
                  <Spinner className="size-6 text-muted-foreground" />
                </div>
              )}
            </div>
            <DialogFooter className={dialogLayout.footer}>
              {canEdit && type && (
                <Button variant="outline" onClick={() => setEditing(true)}>
                  Change settings
                </Button>
              )}
              <Button
                variant={ready ? "default" : "outline"}
                onClick={onClose}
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
