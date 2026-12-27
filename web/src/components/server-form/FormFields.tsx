import { InfoIcon } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { isAsked, type FieldNode, type Values } from "./values"

/** Explains a field to those who ask. */
function Info({ field }: { field: FieldNode }) {
  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="-my-1 size-6 text-muted-foreground"
            aria-label={`About ${field.label}`}
          />
        }
      >
        <InfoIcon className="size-4" />
      </PopoverTrigger>
      <PopoverContent align="start" className="w-80 gap-2">
        <PopoverTitle>{field.label}</PopoverTitle>
        <p className="break-words whitespace-pre-line text-muted-foreground">
          {field.info}
        </p>
      </PopoverContent>
    </Popover>
  )
}

/** Draws the fields that the server describes. */
export function FormFields({
  fields,
  values,
  onChange,
  secretsSet = [],
  disabled,
}: {
  fields: FieldNode[]
  values: Values
  onChange: (values: Values) => void
  /** The secrets that the server has, which can stay empty. */
  secretsSet?: string[]
  disabled?: boolean
}) {
  return fields
    .filter((f) => isAsked(f, values))
    .map((field) => {
      const id = `field-${field.name}`
      const kept = secretsSet.includes(field.name)
      const set = (value: string) =>
        onChange({ ...values, [field.name]: value })
      return (
        <div key={field.name} className="flex flex-col gap-2">
          <div className="flex items-center gap-1">
            <Label htmlFor={id}>
              {field.label}
              {!field.required && (
                <span className="font-normal text-muted-foreground">
                  (optional)
                </span>
              )}
            </Label>
            {field.info && <Info field={field} />}
          </div>
          {field.kind === "CHOICE" ? (
            <Select
              value={values[field.name]}
              onValueChange={(v) => v && set(v)}
              items={Object.fromEntries(
                field.choices.map((c) => [c.value, c.label])
              )}
              disabled={disabled}
            >
              <SelectTrigger id={id} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {field.choices.map((c) => (
                    <SelectItem key={c.value} value={c.value}>
                      {c.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          ) : (
            <Input
              id={id}
              type={field.kind === "SECRET" ? "password" : "text"}
              autoComplete={field.kind === "SECRET" ? "new-password" : "off"}
              value={values[field.name] ?? ""}
              onChange={(e) => set(e.target.value)}
              placeholder={
                kept ? "Leave empty to keep it" : (field.example ?? undefined)
              }
              required={field.required && !kept}
              disabled={disabled}
            />
          )}
          <p className="text-xs text-muted-foreground">{field.help}</p>
        </div>
      )
    })
}
