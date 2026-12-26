import { useEffect, useState, type FormEvent } from "react"
import { useMutation } from "@apollo/client/react"
import {
  CheckIcon,
  ClockIcon,
  HandIcon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react"
import { CopyButton } from "@/components/custom/CopyButton"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { COMPLETE_STORAGE_STEP, RETRY_STORAGE_BACKEND } from "./backendQueries"
import { StorageFields } from "./StorageFields"
import {
  startValues,
  toInput,
  type BackendNode,
  type StepNode,
  type Values,
} from "./types"

function StepIcon({ step, number }: { step: StepNode; number: number }) {
  return (
    <div
      className={cn(
        "flex size-7 shrink-0 items-center justify-center rounded-full border text-xs font-medium [&_svg]:size-4",
        step.state === "PENDING" && "bg-muted text-muted-foreground",
        step.state === "DONE" &&
          "border-foreground bg-foreground text-background",
        step.state === "FAILED" &&
          "border-destructive bg-destructive/10 text-destructive"
      )}
    >
      {step.state === "DONE" ? (
        <CheckIcon aria-label="Done" />
      ) : step.state === "FAILED" ? (
        <XIcon aria-label="Failed" />
      ) : step.state === "RUNNING" ? (
        <Spinner />
      ) : step.state === "WAITING" ? (
        <ClockIcon aria-label="Waiting" />
      ) : step.state === "BY_HAND" ? (
        <HandIcon aria-label="Up to you" />
      ) : (
        number
      )}
    </div>
  )
}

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
  const text =
    seconds < 60 ? `${seconds} s` : `${Math.ceil(seconds / 60)} min`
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

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    try {
      await complete({
        variables: { id: backend.id, step: step.key, values: toInput(values) },
      })
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-4 pt-2">
      <ol className="flex flex-col gap-3">
        {step.instructions.map(({ text, code }, i) => (
          <li key={i} className="flex flex-col gap-2 text-sm">
            {text}
            {code && (
              <div className="flex items-start gap-2 rounded-lg border bg-muted/40 p-3">
                <code className="min-w-0 flex-1 self-center text-xs break-all whitespace-pre-wrap select-all">
                  {code}
                </code>
                <CopyButton text={code} label="Copy this" />
              </div>
            )}
          </li>
        ))}
      </ol>
      <StorageFields
        fields={step.enter}
        values={values}
        onChange={setValues}
        disabled={loading}
      />
      {error && (
        <p className="text-sm font-medium text-destructive">{error}</p>
      )}
      <Button type="submit" size="sm" className="self-start" disabled={loading}>
        {loading && <Spinner />}
        I've done this
      </Button>
    </form>
  )
}

/** What to know about a step from now on. */
export function Warnings({ warnings }: { warnings: string[] }) {
  return warnings.map((w) => (
    <p key={w} className="flex gap-1.5 text-xs text-muted-foreground">
      <TriangleAlertIcon className="mt-0.5 size-3 shrink-0" />
      {w}
    </p>
  ))
}

/** Every step of setting a storage backend up, and how far each of them is right now. */
export function SetupSteps({ backend }: { backend: BackendNode }) {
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
  const still = backend.steps.some((s) =>
    ["FAILED", "WAITING", "BY_HAND"].includes(s.state)
  )
  return (
    <ol className="flex flex-col" aria-live="polite">
      {backend.steps.map((step, i) => (
        <li key={step.key} className="flex gap-3">
          <div className="flex flex-col items-center">
            <StepIcon step={step} number={i + 1} />
            {i < backend.steps.length - 1 && (
              <div
                className={cn(
                  "w-0.5 flex-1 bg-border",
                  step.state === "DONE" && "bg-foreground"
                )}
              />
            )}
          </div>
          <div className="flex min-w-0 flex-1 flex-col gap-1 pt-1 pb-5">
            <div
              className={cn(
                "text-sm font-medium",
                step.state === "PENDING" && "text-muted-foreground"
              )}
            >
              {step.title}
            </div>
            {step.state === "FAILED" && (
              <p className="text-sm break-words text-destructive">
                {step.message}
              </p>
            )}
            {step.state === "WAITING" && (
              <p className="text-sm text-muted-foreground">
                {step.message}
                {Boolean(step.waitsUntil) && <TimeLeft until={step.waitsUntil} />}
              </p>
            )}
            <Warnings warnings={step.warnings} />
            {step.state === "BY_HAND" && (
              <ByHand backend={backend} step={step} />
            )}
            {step.state === "FAILED" && (
              <div className="pt-2">
                <Button size="sm" disabled={loading} onClick={() => again()}>
                  {loading && <Spinner />}
                  Try again
                </Button>
              </div>
            )}
            {step.state === "DONE" && step.entered.length > 0 && still && (
              <Button
                variant="link"
                size="sm"
                className="h-auto self-start p-0 text-xs"
                disabled={loading}
                onClick={() => again(step.key)}
              >
                Change what you entered
              </Button>
            )}
          </div>
        </li>
      ))}
      {error && (
        <li className="text-sm font-medium text-destructive">{error}</li>
      )}
    </ol>
  )
}
