import { useEffect, useState, type FormEvent } from "react"
import { useApolloClient } from "@apollo/client/react"
import { CopyField } from "@/components/custom/CopyField"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { OptionCards } from "@/components/custom/OptionCards"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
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
import { CONNECTION_TYPES, connectionFor } from "./connections"
import { UPDATE_IDENTITY_PROVIDER } from "./idpQueries"
import type { IdentityProviderNode } from "./types"

// People signing in through a provider start as ordinary members. Giving
// someone more is done afterwards, by an administrator, in Users.
const DEFAULT_ROLE = "MEMBER"

const STEPS = ["Provider", "Connection", "People"]
const [PROVIDER, CONNECTION, PEOPLE] = [0, 1, 2]

const parseDomains = (s: string) =>
  s
    .split(/[\s,]+/)
    .map((d) => d.replace(/^@/, "").trim())
    .filter(Boolean)

/**
 * Adds a provider step by step, or edits one on a single page. The name and how users are created are the
 * same for every provider type; the connection settings come from the type's
 * entry in CONNECTION_TYPES.
 */
export function ProviderDialog({
  provider,
  onClose,
}: {
  /** The provider to edit; omitted to create one. */
  provider?: IdentityProviderNode
  onClose: () => void
}) {
  const client = useApolloClient()
  const editing = Boolean(provider)
  const [step, setStep] = useState(PROVIDER)
  const [type, setType] = useState(provider?.type ?? CONNECTION_TYPES[0].type)
  const connection = connectionFor(type)

  const [name, setName] = useState(provider?.name ?? "")
  const [jitUsers, setJitUsers] = useState(provider?.jitUsers ?? true)
  const [domains, setDomains] = useState(
    (provider?.allowedEmailDomains ?? []).join(", ")
  )
  // The settings of the connection, whose shape only its type knows.
  const [state, setState] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [createdUri, setCreatedUri] = useState<string | null>(null)

  useEffect(() => {
    let current = true
    connection?.load(client, provider).then(
      (loaded) => current && setState(loaded),
      (err) => current && setError(errorMessage(err))
    )
    return () => {
      current = false
    }
    // What was typed stays when the list behind the dialog is loaded again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connection])

  if (!connection) return null

  const changeType = (next: string) => {
    setType(next)
    setState(null)
    setError(null)
  }

  const goTo = (next: number) => {
    setError(null)
    setStep(next)
  }

  const save = async () => {
    setError(null)
    setBusy(true)
    const common = {
      name,
      jitUsers,
      allowedEmailDomains: parseDomains(domains),
    }
    let uri: string | undefined
    try {
      if (provider) {
        await client.mutate({
          mutation: UPDATE_IDENTITY_PROVIDER,
          variables: { id: provider.id, input: common },
        })
        await connection.update(client, provider.id, state)
      } else {
        uri = await connection.create(
          client,
          { ...common, defaultRole: DEFAULT_ROLE },
          state
        )
      }
      await client.refetchQueries({ include: ["IdentityProviders"] })
      if (uri) setCreatedUri(uri)
      else onClose()
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (editing || step === PEOPLE) return save()
    if (step === CONNECTION && connection.check) {
      setError(null)
      setBusy(true)
      try {
        await connection.check(client, state)
      } catch (err) {
        return setError(errorMessage(err))
      } finally {
        setBusy(false)
      }
    }
    goTo(step + 1)
  }

  if (createdUri !== null) {
    return (
      <Dialog open onOpenChange={(open) => !open && onClose()}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Provider added</DialogTitle>
            <DialogDescription>
              One last step: tell {name} where to send people back to after they
              sign in.
            </DialogDescription>
          </DialogHeader>
          <CopyField label="Redirect URL" text={createdUri} />
          <DialogFooter>
            <Button onClick={onClose}>Done</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    )
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-xl")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle>
            {editing ? `Edit ${provider?.name}` : "Add identity provider"}
          </DialogTitle>
          <DialogDescription>
            {editing
              ? connection.label
              : "Let people sign in with an account they already have."}
          </DialogDescription>
          {!editing && (
            <Stepper
              steps={STEPS}
              current={step}
              onStepChange={goTo}
              disabled={busy}
              className="pt-3"
            />
          )}
        </DialogHeader>

        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>
            {!editing && step === PROVIDER && CONNECTION_TYPES.length > 1 && (
              <OptionCards
                label="Provider type"
                options={CONNECTION_TYPES.map((c) => ({
                  value: c.type,
                  title: c.label,
                  description: c.description,
                }))}
                value={type}
                onChange={changeType}
                className="sm:grid-cols-2"
              />
            )}
            {(editing || step === PROVIDER) && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="idp-name">Name</Label>
                <Input
                  id="idp-name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="Acme single sign-on"
                  autoFocus
                  required
                  disabled={busy}
                />
                <p className="text-xs text-muted-foreground">
                  Shown on the sign-in page, as "Login with {name || "…"}".
                </p>
              </div>
            )}
            {(editing || step === CONNECTION) &&
              (state ? (
                <connection.Fields
                  state={state}
                  onChange={setState}
                  editing={editing}
                  disabled={busy}
                />
              ) : (
                !error && <Spinner className="mx-auto my-8 size-5" />
              ))}
            {(editing || step === PEOPLE) && (
              <div className="flex flex-col gap-3 rounded-lg border p-3">
                <div className="flex items-start gap-2">
                  <Checkbox
                    id="idp-jit"
                    checked={jitUsers}
                    onCheckedChange={(v) => setJitUsers(v === true)}
                    disabled={busy}
                    className="mt-0.5"
                  />
                  <div className="flex flex-col gap-1">
                    <Label htmlFor="idp-jit">
                      Create accounts on first sign-in
                    </Label>
                    <p className="text-xs text-muted-foreground">
                      {jitUsers
                        ? "Anyone who signs in with this provider gets an account, as a member."
                        : "Only people who already have an account can sign in."}
                    </p>
                  </div>
                </div>
                <div className="flex flex-col gap-2">
                  <Label htmlFor="idp-domains">Allowed email domains</Label>
                  <Input
                    id="idp-domains"
                    value={domains}
                    onChange={(e) => setDomains(e.target.value)}
                    placeholder="acme.com, acme.org"
                    disabled={busy}
                  />
                  <p className="text-xs text-muted-foreground">
                    Leave empty to allow any address the provider vouches for.
                  </p>
                </div>
              </div>
            )}
          </div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button
              type="button"
              variant="outline"
              onClick={
                editing || step === PROVIDER ? onClose : () => goTo(step - 1)
              }
              disabled={busy}
            >
              {editing || step === PROVIDER ? "Cancel" : "Back"}
            </Button>
            <Button
              type="submit"
              disabled={busy || (!state && (editing || step !== PROVIDER))}
            >
              {busy && <Spinner className="mr-2 size-4" />}
              {editing
                ? "Save changes"
                : step === PEOPLE
                  ? "Add provider"
                  : "Continue"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
