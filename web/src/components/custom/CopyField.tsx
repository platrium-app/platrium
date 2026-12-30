import { CopyButton } from "@/components/custom/CopyButton"
import { Label } from "@/components/ui/label"

/** A value to enter somewhere else. */
export function CopyField({
  label,
  text,
  hint,
}: {
  label: string
  text: string
  hint?: string
}) {
  return (
    <div className="flex flex-col gap-2">
      <Label>{label}</Label>
      <div className="flex items-center gap-3 rounded-lg border bg-muted/40 px-3 py-2">
        <code className="min-w-0 flex-1 text-xs break-all select-all">
          {text}
        </code>
        <CopyButton text={text} label={`Copy ${label}`} />
      </div>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  )
}
