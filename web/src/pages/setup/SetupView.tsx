import { useEffect, useRef, useState, type ReactNode } from "react"
import { ChevronDownIcon, ChevronLeftIcon, ChevronRightIcon } from "lucide-react"
import { AuthLayout } from "@/layouts/AuthLayout"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { Stepper } from "@/components/ui/stepper"

const STEPS = [
  {
    name: "Organization",
    title: "Name your organization",
    description: "Welcome to Platrium. It takes three short steps to get this server ready.",
  },
  {
    name: "Administrator",
    title: "Create your account",
    description: "You will be the first administrator, who can add people and decide how they sign in.",
  },
  {
    name: "Review",
    title: "Check and finish",
    description: "Nothing is saved until you finish.",
  },
]
const ORGANIZATION = 0
const ADMINISTRATOR = 1
const REVIEW = 2

const LABELS: Record<string, string> = {
  standalone: "Standalone (one engine)",
  cluster: "Cluster (many servers)",
  postgres: "PostgreSQL",
  mysql: "MySQL",
  mariadb: "MariaDB",
  sqlite: "SQLite",
  badger: "Badger (built in)",
  dynamodb: "Amazon DynamoDB",
  attachedfs: "This server's disk",
  "": "You add it after you sign in",
}
const label = (value: string) => LABELS[value] ?? value

/** What the server runs on, which its settings decide and not this page. */
interface System {
  deployment_type: string
  database: string
  key_value_store: string
  file_storage: string
}

// Loads the app again, which now finds a server that is set up.
const goToSignIn = () => window.location.replace("/login")

/** Onboarding: names the organization and creates its first administrator. */
export default function SetupView() {
  const [step, setStep] = useState(ORGANIZATION)
  const [organization, setOrganization] = useState("")
  const [name, setName] = useState("")
  const [email, setEmail] = useState("")
  const [password, setPassword] = useState("")
  const [repeated, setRepeated] = useState("")
  const [error, setError] = useState("")
  const [saving, setSaving] = useState(false)
  const [alreadyDone, setAlreadyDone] = useState(false)

  const [system, setSystem] = useState<System | null>(null)
  useEffect(() => {
    fetch("/api/setup")
      .then((res) => (res.ok ? res.json() : null))
      .then((state) => setSystem(state?.system ?? null))
      // The review leaves these rows out then.
      .catch(() => {})
  }, [])

  const differs = repeated !== "" && repeated !== password

  const goTo = (next: number) => {
    setError("")
    setStep(next)
  }

  const finish = async () => {
    setError("")
    setSaving(true)
    try {
      const res = await fetch("/api/setup", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ organization_name: organization, display_name: name, email, password }),
      })
      if (res.ok) {
        // Signing in leads back there.
        if (system?.file_storage === "") window.location.replace("/admin/storage-backends?add")
        else goToSignIn()
        return
      }
      if (res.status === 409) {
        setAlreadyDone(true)
        return
      }
      const body = await res.json().catch(() => null)
      const message: string = (res.status === 400 && body?.message) || "Something went wrong. Please try again."
      setError(message.charAt(0).toUpperCase() + message.slice(1))
    } catch {
      setError("The server can't be reached. Please try again.")
    }
    setSaving(false)
  }

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (step === REVIEW) {
      finish()
    } else if (step !== ADMINISTRATOR || password === repeated) {
      goTo(step + 1)
    }
  }

  if (alreadyDone) {
    return (
      <AuthLayout terms={false}>
        <Card>
          <CardHeader className="text-center">
            <CardTitle className="text-xl">This server is already set up</CardTitle>
            <CardDescription>
              Somebody else finished the setup first. Ask them for an account.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Button className="w-full" onClick={goToSignIn}>Go to sign in</Button>
          </CardContent>
        </Card>
      </AuthLayout>
    )
  }

  return (
    <AuthLayout terms={false}>
      <Stepper
        steps={STEPS.map((s) => s.name)}
        current={step}
        onStepChange={goTo}
        disabled={saving}
      />
      <Card>
        <CardHeader>
          <CardTitle className="text-xl">{STEPS[step].title}</CardTitle>
          <CardDescription>{STEPS[step].description}</CardDescription>
        </CardHeader>
        <CardContent>
          {/* A form of its own per step, so the browser checks only what is shown. */}
          <form key={step} onSubmit={submit}>
            <FieldGroup>
              {step === ORGANIZATION && (
                <Field>
                  <FieldLabel htmlFor="organization">Organization name</FieldLabel>
                  <Input
                    id="organization"
                    autoComplete="organization"
                    placeholder="Ex. Platrium Foundation"
                    maxLength={100}
                    // More than spaces
                    pattern=".*\S.*"
                    title="Enter a name"
                    required
                    autoFocus
                    value={organization}
                    onChange={(e) => setOrganization(e.target.value)}
                  />
                  <FieldDescription>
                    Your company, team or family. People see it when they sign in.
                  </FieldDescription>
                </Field>
              )}

              {step === ADMINISTRATOR && (
                <>
                  <Field>
                    <FieldLabel htmlFor="name">Full name</FieldLabel>
                    <Input
                      id="name"
                      autoComplete="name"
                      maxLength={100}
                      pattern=".*\S.*"
                      title="Enter a name"
                      required
                      autoFocus
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="email">Email</FieldLabel>
                    <Input
                      id="email"
                      type="email"
                      autoComplete="username"
                      placeholder="example@platrium.org"
                      required
                      value={email}
                      onChange={(e) => setEmail(e.target.value)}
                    />
                    <FieldDescription>You sign in with this address.</FieldDescription>
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="password">Password</FieldLabel>
                    <Input
                      id="password"
                      type="password"
                      autoComplete="new-password"
                      minLength={8}
                      required
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                    />
                    <FieldDescription>At least 8 characters.</FieldDescription>
                  </Field>
                  <Field data-invalid={differs}>
                    <FieldLabel htmlFor="repeated">Confirm password</FieldLabel>
                    <Input
                      id="repeated"
                      type="password"
                      autoComplete="new-password"
                      required
                      aria-invalid={differs}
                      value={repeated}
                      onChange={(e) => setRepeated(e.target.value)}
                    />
                    {differs && <FieldError>The passwords are not the same.</FieldError>}
                  </Field>
                </>
              )}

              {step === REVIEW && (
                <>
                  <Review>
                    <ReviewRow label="Organization" onEdit={saving ? undefined : () => goTo(ORGANIZATION)}>
                      {organization.trim()}
                    </ReviewRow>
                    <ReviewRow label="Administrator" onEdit={saving ? undefined : () => goTo(ADMINISTRATOR)}>
                      {name.trim()}
                      <span className="block font-normal text-muted-foreground">{email}</span>
                    </ReviewRow>
                  </Review>
                  {system && <ServerInfo system={system} />}
                </>
              )}

              {error && <FieldError>{error}</FieldError>}

              <div className="flex justify-end gap-2">
                {step > ORGANIZATION && (
                  <Button type="button" variant="outline" disabled={saving} onClick={() => goTo(step - 1)}>
                    <ChevronLeftIcon data-icon="inline-start" />
                    Back
                  </Button>
                )}
                <Button type="submit" disabled={saving || (step === ADMINISTRATOR && differs)}>
                  {saving && <Spinner />}
                  {step === REVIEW ? "Finish setup" : "Next"}
                  {step !== REVIEW && <ChevronRightIcon data-icon="inline-end" />}
                </Button>
              </div>
            </FieldGroup>
          </form>
        </CardContent>
      </Card>
    </AuthLayout>
  )
}

function Review({ children }: { children: ReactNode }) {
  // There is no field to focus here, and the button that had the focus is gone.
  const list = useRef<HTMLDListElement>(null)
  useEffect(() => list.current?.focus(), [])
  return (
    <dl ref={list} tabIndex={-1} className="divide-y rounded-2xl border outline-none">
      {children}
    </dl>
  )
}

function ReviewRow({
  label,
  setting,
  onEdit,
  children,
}: {
  label: string
  /** The environment variable that decides this. */
  setting?: string
  onEdit?: () => void
  children: ReactNode
}) {
  return (
    <div className="flex items-center gap-3 px-4 py-3">
      <div className="min-w-0 flex-1">
        <dt className="text-xs text-muted-foreground">{label}</dt>
        <dd className="text-sm font-medium wrap-break-word">{children}</dd>
        {setting && <dd className="font-mono text-xs wrap-break-word text-muted-foreground">{setting}</dd>}
      </div>
      {onEdit && (
        <Button type="button" variant="ghost" size="sm" aria-label={`Edit ${label.toLowerCase()}`} onClick={onEdit}>
          Edit
        </Button>
      )}
    </div>
  )
}

/** What the server runs on. Folded, since most people don't need it here. */
function ServerInfo({ system }: { system: System }) {
  // Such as "Standalone, PostgreSQL"
  const summary = [system.deployment_type, system.database]
    .map((value) => label(value).split(" (")[0])
    .join(", ")
  return (
    <Collapsible className="rounded-2xl border">
      <CollapsibleTrigger className="group flex w-full items-center gap-3 rounded-2xl px-4 py-3 text-left outline-none focus-visible:ring-3 focus-visible:ring-ring/50">
        <span className="min-w-0 flex-1">
          <span className="block text-xs text-muted-foreground">Server settings</span>
          <span className="block text-sm font-medium">{summary}</span>
        </span>
        <ChevronDownIcon className="size-4 text-muted-foreground transition-transform group-aria-expanded:rotate-180" />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <dl className="divide-y border-y">
          <ReviewRow label="Deployment" setting="PLATRIUM_DEPLOYMENT_TYPE">{label(system.deployment_type)}</ReviewRow>
          <ReviewRow label="Database" setting="DB_DRIVER">{label(system.database)}</ReviewRow>
          <ReviewRow label="Key-value store" setting="KV_BACKEND">{label(system.key_value_store)}</ReviewRow>
          <ReviewRow label="File storage">{label(system.file_storage)}</ReviewRow>
        </dl>
        <FieldDescription className="px-4 py-3 text-xs">
          The names in capitals are environment variables. To change one, stop the engine and
          start it with another value. Run it with <code>--help</code> to see them all.
        </FieldDescription>
      </CollapsibleContent>
    </Collapsible>
  )
}
