import { SunMoonIcon } from "lucide-react"
import { useTheme, type Theme } from "@/components/theme-provider"
import { THEMES } from "@/components/themes"
import {
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
} from "@/components/ui/dropdown-menu"

/** Light, dark or whatever the device uses. The menu stays open, to compare. */
export function ThemeSwitch() {
  const { theme, setTheme } = useTheme()
  return (
    <div className="flex items-center gap-2.5 py-0.5 pr-1.5 pl-3 text-sm font-medium">
      <SunMoonIcon className="size-4" />
      Theme
      <DropdownMenuRadioGroup
        aria-label="Theme"
        className="ml-auto flex gap-0.5 rounded-full bg-foreground/5 p-0.5"
        value={theme}
        onValueChange={(value) => setTheme(value as Theme)}
      >
        {THEMES.map(({ value, label, icon: Icon }) => (
          <DropdownMenuRadioItem
            key={value}
            value={value}
            aria-label={label}
            title={label}
            className="rounded-full p-1.5 text-muted-foreground data-checked:bg-background data-checked:text-foreground data-checked:shadow-sm [&_[data-slot$=indicator]]:hidden"
          >
            <Icon />
          </DropdownMenuRadioItem>
        ))}
      </DropdownMenuRadioGroup>
    </div>
  )
}
