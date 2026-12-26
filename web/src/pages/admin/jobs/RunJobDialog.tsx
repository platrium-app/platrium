import { useState, type FormEvent } from "react"
import { dialogLayout } from "@/components/custom/dialogLayout"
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
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import type { JobArgNode, JobNode } from "./types"

type ArgValue = string | boolean

/** What the server gets: numbers as numbers, and nothing for a box left empty. */
function toArgs(args: JobArgNode[], values: Record<string, ArgValue>) {
  const out: Record<string, unknown> = {}
  for (const { name, type } of args) {
    const value = values[name]
    if (type === "BOOLEAN") {
      out[name] = value === true
    } else if (typeof value === "string" && value !== "") {
      out[name] =
        type === "NUMBER" ? Number(value) : type === "JSON" ? parseJson(name, value) : value
    }
  }
  return out
}

function parseJson(name: string, text: string): unknown {
  try {
    return JSON.parse(text)
  } catch {
    throw new Error(`${name} must be JSON.`)
  }
}

/** Runs a job now, after asking for the args it takes. The server says which. */
export function RunJobDialog({
  job,
  onRun,
  onClose,
}: {
  job: JobNode
  onRun: (id: string, args: Record<string, unknown>) => Promise<unknown>
  onClose: () => void
}) {
  const [values, setValues] = useState<Record<string, ArgValue>>({})
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setLoading(true)
    setError(null)
    try {
      await onRun(job.id, toArgs(job.args, values))
      onClose()
    } catch (err) {
      setError(errorMessage(err))
      setLoading(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !loading && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle>
            Run <span className="font-mono">{job.id}</span>
          </DialogTitle>
          <DialogDescription>{job.description}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>
            {job.args.length === 0 && (
              <p className="text-sm text-muted-foreground">
                This job doesn't need any arguments.
              </p>
            )}
            {job.args.map((arg) => (
              <ArgField
                key={arg.name}
                arg={arg}
                value={values[arg.name]}
                onChange={(value) =>
                  setValues((v) => ({ ...v, [arg.name]: value }))
                }
                disabled={loading}
              />
            ))}
            {(job.state === "RUNNING" || job.waiting) && (
              <p className="text-sm text-muted-foreground">
                {job.state === "RUNNING" &&
                  "It is running right now, so this run starts after that one. "}
                {job.waiting &&
                  "Another run is waiting to start, and this one takes its place."}
              </p>
            )}
          </div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button
              type="button"
              variant="outline"
              onClick={onClose}
              disabled={loading}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={loading}>
              {loading && <Spinner className="mr-2 size-4" />}
              Run
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

function ArgField({
  arg,
  value,
  onChange,
  disabled,
}: {
  arg: JobArgNode
  value: ArgValue | undefined
  onChange: (value: ArgValue) => void
  disabled: boolean
}) {
  const id = `job-arg-${arg.name}`
  const help = (
    <p id={`${id}-help`} className="text-xs text-muted-foreground">
      {arg.help}
    </p>
  )

  if (arg.type === "BOOLEAN") {
    return (
      <div className="flex items-start gap-2">
        <Checkbox
          id={id}
          checked={value === true}
          onCheckedChange={(checked) => onChange(checked)}
          disabled={disabled}
          aria-label={arg.name}
          aria-describedby={`${id}-help`}
        />
        <div className="flex flex-col gap-1">
          <Label htmlFor={id} className="font-mono">
            {arg.name}
          </Label>
          {help}
        </div>
      </div>
    )
  }
  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor={id}>
        <span className="font-mono">{arg.name}</span>
        {!arg.required && (
          <span className="font-normal text-muted-foreground">Optional</span>
        )}
      </Label>
      {help}
      <Input
        id={id}
        type={arg.type === "NUMBER" ? "number" : "text"}
        step={arg.type === "NUMBER" ? "any" : undefined}
        value={typeof value === "string" ? value : ""}
        onChange={(e) => onChange(e.target.value)}
        required={arg.required}
        disabled={disabled}
        autoComplete="off"
        aria-describedby={`${id}-help`}
      />
    </div>
  )
}
