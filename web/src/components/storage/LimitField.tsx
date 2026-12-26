import { useId } from "react"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { UNITS, type LimitDraft, type LimitKind, type Unit } from "./limit"

/** Asks for a storage limit: none, a size, or the default if there is one. */
export function LimitField({
  label,
  hint,
  value,
  onChange,
  defaultLabel,
  disabled,
}: {
  label: string
  hint?: string
  value: LimitDraft
  onChange: (value: LimitDraft) => void
  /** What the default is. Without it there is no such choice. */
  defaultLabel?: string
  disabled?: boolean
}) {
  const id = useId()
  const kinds: Partial<Record<LimitKind, string>> = {
    ...(defaultLabel ? { DEFAULT: defaultLabel } : {}),
    UNLIMITED: "Unlimited",
    CUSTOM: "Limited to",
  }

  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor={id}>{label}</Label>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      <div className="flex gap-2">
        <Select
          value={value.kind}
          onValueChange={(kind) => kind && onChange({ ...value, kind: kind as LimitKind })}
          items={kinds}
          disabled={disabled}
        >
          <SelectTrigger id={id} className="min-w-0 flex-1">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {Object.entries(kinds).map(([kind, text]) => (
                <SelectItem key={kind} value={kind}>
                  {text}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        {value.kind === "CUSTOM" && (
          <>
            <Input
              type="number"
              min="0.01"
              step="0.01"
              required
              className="w-24"
              aria-label={`${label}: size`}
              value={value.amount}
              onChange={(e) => onChange({ ...value, amount: e.target.value })}
              disabled={disabled}
            />
            <Select
              value={value.unit}
              onValueChange={(unit) => unit && onChange({ ...value, unit: unit as Unit })}
              disabled={disabled}
            >
              <SelectTrigger aria-label={`${label}: unit`}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {Object.keys(UNITS).map((unit) => (
                    <SelectItem key={unit} value={unit}>
                      {unit}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </>
        )}
      </div>
    </div>
  )
}
