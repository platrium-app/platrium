import {
  Field,
  FieldContent,
  FieldDescription,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field"
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"

export type Option<T extends string> = {
  value: T
  title: string
  description: string
}

/** A choice between a few options that need some words each. */
export function OptionCards<T extends string>({
  label,
  options,
  value,
  onChange,
  disabled,
}: {
  label: string
  options: Option<T>[]
  value: T
  onChange: (value: T) => void
  disabled?: boolean
}) {
  return (
    <RadioGroup
      aria-label={label}
      value={value}
      onValueChange={onChange}
      disabled={disabled}
    >
      {options.map((o) => (
        <FieldLabel key={o.value} htmlFor={`option-${o.value}`}>
          <Field orientation="horizontal">
            <FieldContent>
              <FieldTitle>{o.title}</FieldTitle>
              <FieldDescription>{o.description}</FieldDescription>
            </FieldContent>
            <RadioGroupItem value={o.value} id={`option-${o.value}`} />
          </Field>
        </FieldLabel>
      ))}
    </RadioGroup>
  )
}
