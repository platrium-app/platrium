import { useEffect, useState, type FormEvent, type ReactNode } from "react"
import { useMutation } from "@apollo/client/react"
import {
  CircleCheckIcon,
  CircleIcon,
  CircleXIcon,
  ClockIcon,
  HandIcon,
  TriangleAlertIcon,
} from "lucide-react"
import { FormFields } from "@/components/server-form/FormFields"
import { Instructions } from "@/components/server-form/Instructions"
import {
  startValues,
  toInput,
  type Values,
} from "@/components/server-form/values"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { COMPLETE_STORAGE_STEP, RETRY_STORAGE_BACKEND } from "./backendQueries"
import type { BackendNode, StepNode } from "./types"
import { WebhookInstructions } from "./Webhook"

const ICONS = {
  PENDING: <CircleIcon className="text-muted-foreground/50" />,
  RUNNING: <Spinner />,
  WAITING: <ClockIcon className="text-muted-foreground" aria-label="Waiting" />,
  BY_HAND: <HandIcon aria-label="Action required" />,
  DONE: (
    <CircleCheckIcon
      className="text-emerald-600 dark:text-emerald-400"
      aria-label="Done"
    />
  ),
  FAILED: <CircleXIcon className="text-destructive" aria-label="Failed" />,
} satisfies Record<StepNode["state"], ReactNode>

/** Counts down to when a step that waits gives up. */
function TimeLeft({ until }: { until: unknown }) {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])
  const seconds = Math.max(
    0,
    Math.round((Date.parse(String(until)) - now) / 1000)
  )
  const text = seconds < 60 ? `${seconds} s` : `${Math.ceil(seconds / 60)} min`
  return <span className="tabular-nums"> At most {text} more.</span>
}

/** What to do at the provider, and what to enter after that. */
function ByHand({ backend, step }: { backend: BackendNode; step: StepNode }) {
  const [complete, { loading }] = useMutation(COMPLETE_STORAGE_STEP, {
    refetchQueries: ["StorageBackends"],
  })
  const [values, setValues] = useState<Values>(() =>
    startValues(step.enter, step.entered)
  )
  const [error, setError] = useState<string | null>(null)
  const waitsForToken = step.webhook && !backend.webhook?.tokenCreatedAt

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    try {
      await complete({
        variables: {
          id: backend.id,
          step: step.key,
          values: toInput(step.enter, values),
        },
      })
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <form onSubmit={submit} className="flex w-full flex-col gap-4 pt-2">
      {step.webhook ? (
        <WebhookInstructions backend={backend} step={step} />
      ) : (
        <Instructions instructions={step.instructions} />
      )}
      <FormFields
        fields={step.enter}
        values={values}
        onChange={setValues}
        disabled={loading}
      />
      {error && <p className="text-sm font-medium text-destructive">{error}</p>}
      {!waitsForToken && (
        <Button
          type="submit"
          size="sm"
          className="self-start"
          disabled={loading}
        >
          {loading && <Spinner />}
          I've done this
        </Button>
      )}
    </form>
  )
}

function Warnings({ warnings }: { warnings: string[] }) {
  return warnings.map((w) => (
    <p key={w} className="flex gap-2 text-sm text-muted-foreground">
      <TriangleAlertIcon className="mt-0.5 size-4 shrink-0" />
      {w}
    </p>
  ))
}

/** What to know about a storage backend from now on. */
export function GoodToKnow({ backend }: { backend: BackendNode }) {
  const warnings = backend.steps.flatMap((s) => s.warnings)
  if (warnings.length === 0) return null
  return (
    <section className="flex flex-col gap-2 rounded-lg bg-muted/50 px-4 py-3">
      <h3 className="text-sm font-medium">Good to know</h3>
      <Warnings warnings={warnings} />
    </section>
  )
}

/** The steps of setting a storage backend up, or of removing it, and how far each of them is right now. */
export function StepList({
  backend,
  steps,
}: {
  backend: BackendNode
  steps: StepNode[]
}) {
  const [retry, { loading }] = useMutation(RETRY_STORAGE_BACKEND, {
    refetchQueries: ["StorageBackends"],
  })
  const [error, setError] = useState<string | null>(null)

  const again = async (fromStep?: string) => {
    setError(null)
    try {
      await retry({ variables: { id: backend.id, fromStep } })
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  // What was entered can be corrected while nothing runs.
  const still = steps.some((s) =>
    ["FAILED", "WAITING", "BY_HAND"].includes(s.state)
  )
  return (
    <>
      <ol className="divide-y rounded-lg border" aria-live="polite">
        {steps.map((step) => (
          <li key={step.key} className="flex gap-3 px-4 py-3 text-sm">
            <div className="flex h-5 shrink-0 items-center [&_svg]:size-4">
              {ICONS[step.state]}
            </div>
            <div className="flex min-w-0 flex-1 flex-col items-start gap-1">
              <div
                className={cn(
                  step.state === "PENDING"
                    ? "text-muted-foreground"
                    : "font-medium"
                )}
              >
                {step.title}
              </div>
              {step.state === "FAILED" && (
                <p className="max-w-full break-words text-destructive first-letter:uppercase">
                  {step.message}
                </p>
              )}
              {step.state === "WAITING" && (
                <p className="text-muted-foreground">
                  {step.message}
                  {Boolean(step.waitsUntil) && (
                    <TimeLeft until={step.waitsUntil} />
                  )}
                </p>
              )}
              {step.state === "BY_HAND" && (
                <>
                  <Warnings warnings={step.warnings} />
                  <ByHand backend={backend} step={step} />
                </>
              )}
              {step.state === "DONE" &&
                (step.entered.length > 0 || step.webhook) &&
                still && (
                  <Button
                    variant="link"
                    size="sm"
                    className="h-auto p-0 text-xs"
                    disabled={loading}
                    onClick={() => again(step.key)}
                  >
                    {step.webhook ? "Do this again" : "Change what you entered"}
                  </Button>
                )}
            </div>
            {step.state === "FAILED" && (
              <Button
                variant="outline"
                size="sm"
                disabled={loading}
                onClick={() => again()}
              >
                {loading && <Spinner />}
                Try again
              </Button>
            )}
          </li>
        ))}
      </ol>
      {error && <p className="text-sm font-medium text-destructive">{error}</p>}
    </>
  )
}
