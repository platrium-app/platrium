import { MonitorIcon, MoonIcon, SunIcon } from "lucide-react"

export const THEMES = [
  { value: "light", label: "Light", icon: SunIcon },
  { value: "dark", label: "Dark", icon: MoonIcon },
  { value: "system", label: "Same as this device", icon: MonitorIcon },
] as const
