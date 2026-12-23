import { Fragment } from "react"
import { cn } from "cn"
import { CheckIcon } from "lucide-react"

/**
 * Numbered steps with lines between them. Finished steps can be clicked to go
 * back to them; the ones ahead can't, so nobody skips one.
 */
function Stepper({
  steps,
  current,
  onStepChange,
  disabled,
  className,
  ...props
}: Omit<React.ComponentProps<"ol">, "children"> & {
  /** The name of each step, for screen readers. */
  steps: string[]
  /** The index of the step that is shown. */
  current: number
  onStepChange: (step: number) => void
  disabled?: boolean
}) {
  return (
    <ol
      data-slot="stepper"
      className={cn("flex w-full items-center gap-2", className)}
      {...props}
    >
      {steps.map((name, i) => {
        const state = i < current ? "done" : i === current ? "current" : "ahead"
        return (
          <Fragment key={name}>
            {i > 0 && (
              <li
                role="presentation"
                className={cn(
                  "h-0.5 flex-1 rounded-full bg-border transition-colors",
                  i <= current && "bg-primary"
                )}
              />
            )}
            <li>
              <button
                type="button"
                data-state={state}
                aria-label={`Step ${i + 1}: ${name}`}
                aria-current={state === "current" ? "step" : undefined}
                disabled={disabled || state !== "done"}
                onClick={() => onStepChange(i)}
                className={cn(
                  "flex size-8 items-center justify-center rounded-full border text-sm font-medium outline-none transition-colors focus-visible:ring-3 focus-visible:ring-ring/50 [&_svg]:size-4",
                  state === "ahead"
                    ? "bg-muted text-muted-foreground"
                    : "border-primary bg-primary text-primary-foreground",
                  state === "done" && "enabled:hover:bg-primary/80"
                )}
              >
                {state === "done" ? <CheckIcon /> : i + 1}
              </button>
            </li>
          </Fragment>
        )
      })}
    </ol>
  )
}

export { Stepper }
