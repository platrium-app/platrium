import { Check } from "lucide-react"
import type { ItemColor } from "@/graphql/graphql"
import { COLOR_SHADES, ITEM_COLORS } from "@/lib/colors"
import { cn } from "@/lib/utils"

/** A row of colors to choose one from. */
export function ColorPicker({
  value,
  onChange,
  disabled,
}: {
  value: ItemColor | null
  onChange: (color: ItemColor) => void
  disabled?: boolean
}) {
  return (
    <div role="radiogroup" aria-label="Color" className="flex flex-wrap gap-2">
      {ITEM_COLORS.map((color) => (
        <button
          key={color}
          type="button"
          role="radio"
          aria-checked={value === color}
          aria-label={COLOR_SHADES[color].label}
          title={COLOR_SHADES[color].label}
          disabled={disabled}
          onClick={() => onChange(color)}
          className={cn(
            "flex size-7 items-center justify-center rounded-full text-white outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2",
            COLOR_SHADES[color].dot
          )}
        >
          {value === color && <Check className="size-4" />}
        </button>
      ))}
    </div>
  )
}
