// What the desktop app uses of the web app. It imports nothing else from here.

export { default as PlatriumLogo } from "@/assets/PlatriumLogo"
export { ItemName } from "@/components/custom/ItemName"
export { ThemeSwitch } from "@/components/custom/ThemeSwitch"
export { ConfirmModal } from "@/components/modals/ConfirmModal"
export { ThemeProvider } from "@/components/theme-provider"
export { Avatar, AvatarFallback } from "@/components/ui/avatar"
export { Button } from "@/components/ui/button"
export {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
export { Input } from "@/components/ui/input"
export { Label } from "@/components/ui/label"
export { Spinner } from "@/components/ui/spinner"
export { createCache } from "@/lib/apolloCache"
export { GET_ME } from "@/hooks/usePermissions"
