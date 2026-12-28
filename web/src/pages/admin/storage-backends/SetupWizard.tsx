import { useState, type FormEvent } from "react"
import { useMutation } from "@apollo/client/react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { FormFields } from "@/components/server-form/FormFields"
import { Instructions } from "@/components/server-form/Instructions"
import {
  startValues,
  toInput,
  type Values,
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
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldLabel,
  FieldLegend,
  FieldSet,
  FieldTitle,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import {
  ADD_STORAGE_BACKEND,
  RECONFIGURE_STORAGE_BACKEND,
} from "./backendQueries"
import { PoolSelect } from "./PoolSelect"
import { GoodToKnow, StepList } from "./SetupSteps"
import {
  DEFAULT_POOL,
  currentStep,
  inSetup,
  type PoolNode,
  type BackendNode,
  type BackendType,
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

/** The kinds of storage there are, one card each. */
function ChooseBackend({
  types,
  value,
  onChange,
}: {
  types: BackendType[]
  value?: string
  onChange: (type: BackendType) => void
}) {
  return (
    <RadioGroup
      aria-label="Backend"
      value={value}
      onValueChange={(id) => {
        const next = types.find((t) => t.id === id)
        if (next) onChange(next)
      }}
    >
      {types.map((t) => (
        <FieldLabel key={t.id} htmlFor={`backend-${t.id}`}>
          <Field orientation="horizontal">
            <FieldContent>
              <FieldTitle>{t.title}</FieldTitle>
              <FieldDescription>{t.description}</FieldDescription>
            </FieldContent>
            <RadioGroupItem value={t.id} id={`backend-${t.id}`} />
          </Field>
        </FieldLabel>
      ))}
    </RadioGroup>
  )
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
  pools,
  pool: startPool = DEFAULT_POOL,
  backend,
  onAdded,
  onClose,
}: {
  types: BackendType[]
  pools: PoolNode[]
  /** The ID of the one that is chosen at first. */
  pool?: string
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
  const [reconfigure, saving] = useMutation(
    RECONFIGURE_STORAGE_BACKEND,
    refetch
  )
  const busy = adding.loading || saving.loading

  const [page, setPage] = useState<"backend" | "settings" | "progress">(
    backend ? "progress" : "backend"
  )
  const [typeId, setTypeId] = useState(backend?.type ?? types[0]?.id)
  const type = types.find((t) => t.id === typeId)
  const fields = type?.fields ?? []
  const [name, setName] = useState("")
  const [pool, setPool] = useState(startPool)
  const [values, setValues] = useState<Values>(() =>
    startValues(fields, backend?.settings)
  )
  const [byHand, setByHand] = useState(backend?.byHand ?? false)
  const [error, setError] = useState<string | null>(null)

  const goTo = (next: typeof page) => {
    setError(null)
    setPage(next)
  }

  const chooseType = (next: BackendType) => {
    setTypeId(next.id)
    setValues(startValues(next.fields))
    setByHand(false)
  }

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (page === "backend") return goTo("settings")
    setError(null)
    try {
      const settings = toInput(fields, values)
      if (backend) {
        await reconfigure({ variables: { id: backend.id, settings, byHand } })
      } else {
        const { data } = await add({
          variables: { input: { name, type: typeId!, settings, byHand, pool } },
        })
        if (data) onAdded(data.addStorageBackend.id)
      }
      setPage("progress")
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  const form = {
    values,
    onChange: setValues,
    secretsSet: backend?.secretsSet,
    disabled: busy,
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
              ? "Add Storage Backend"
              : page === "settings"
                ? "Change settings"
                : backend.name
                  ? `Setup of ${backend.name}`
                  : "Setup progress"}
          </DialogTitle>
          <DialogDescription>
            {page === "backend"
              ? "Choose where files are kept."
              : page === "settings"
                ? `Settings for ${type?.title ?? backend?.typeTitle}.`
                : backend && progress(backend)}
          </DialogDescription>
        </DialogHeader>

        {page !== "progress" ? (
          <form onSubmit={submit} className={dialogLayout.form}>
            <div className={cn(dialogLayout.body, "gap-5")}>
              {page === "backend" ? (
                <ChooseBackend
                  types={types}
                  value={typeId}
                  onChange={chooseType}
                />
              ) : (
                <>
                  {!backend && (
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
                  )}
                  {!backend && pools.length > 1 && (
                    <PoolSelect
                      pools={pools}
                      value={pool}
                      onChange={setPool}
                      disabled={busy}
                    />
                  )}
                  <FormFields
                    {...form}
                    fields={fields.filter((f) => !f.isKey)}
                  />
                  {type?.canSetUpByHand && (
                    <WhoSetsUp
                      type={type}
                      byHand={byHand}
                      onChange={setByHand}
                      disabled={busy}
                    />
                  )}
                  {type && (
                    <Instructions
                      instructions={byHand ? type.beforeByHand : type.before}
                      values={values}
                    />
                  )}
                  <FormFields
                    {...form}
                    fields={fields.filter((f) => f.isKey)}
                  />
                </>
              )}
            </div>
            {error && <p className={dialogLayout.error}>{error}</p>}
            <DialogFooter className={dialogLayout.footer}>
              <Button
                type="button"
                variant="outline"
                onClick={
                  page === "backend"
                    ? onClose
                    : () => goTo(backend ? "progress" : "backend")
                }
                disabled={busy}
              >
                {page === "backend" ? "Cancel" : "Back"}
              </Button>
              <Button type="submit" disabled={busy || !type}>
                {busy && <Spinner />}
                {page === "backend"
                  ? "Continue"
                  : backend
                    ? "Save and start again"
                    : "Add"}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <>
            <div className={dialogLayout.body}>
              {backend ? (
                <>
                  <StepList backend={backend} steps={backend.steps} />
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
                <Button variant="outline" onClick={() => goTo("settings")}>
                  Change settings
                </Button>
              )}
              <Button variant={ready ? "default" : "outline"} onClick={onClose}>
                {ready ? "Done" : "Close"}
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
