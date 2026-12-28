// What the desktop app uses of the web app. It imports nothing else from here.

export { default as PlatriumLogo } from "@/assets/PlatriumLogo"
export { ClientList } from "@/components/clients/ClientList"
export { useClients } from "@/components/clients/useClients"
export { FileTransferStack } from "@/components/custom/FileTransferStack"
export { SearchButton } from "@/components/search/SearchButton"
export { ItemName } from "@/components/custom/ItemName"
export { ThemeSwitch } from "@/components/custom/ThemeSwitch"
export { ConfirmModal } from "@/components/modals/ConfirmModal"
export { MainSidebarPanel } from "@/components/sidebar/MainSidebarPanel"
export { ACCOUNT_NAV_ITEMS } from "@/components/sidebar/nav-config"
export { SidebarShell } from "@/components/sidebar/SidebarShell"
export { ThemeProvider } from "@/components/theme-provider"
export { Avatar, AvatarFallback } from "@/components/ui/avatar"
export { Button } from "@/components/ui/button"
export {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
export { Input } from "@/components/ui/input"
export { Label } from "@/components/ui/label"
export { SidebarMenu, SidebarMenuButton, SidebarMenuItem } from "@/components/ui/sidebar"
export { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"
export { Spinner } from "@/components/ui/spinner"
export { AuthContext } from "@/contexts/AuthContext"
export { BreadcrumbProvider, useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
export { LiveUpdatesProvider } from "@/contexts/LiveUpdatesContext"
export { UploadContext } from "@/contexts/UploadContext"
export { usePermissions } from "@/hooks/usePermissions"
export { useTransfers } from "@/hooks/useTransfers"
export { default as RootLayout } from "@/layouts/RootLayout"
export { client } from "@/lib/apollo"
export { canDownloadItems } from "@/lib/utils"
export { GET_DRIVES } from "@/pages/drives/driveQueries"
export { default as SharedDrivesView } from "@/pages/drives/SharedDrivesView"
export { default as FolderRootView } from "@/pages/folder/FolderRootView"
export { FOLDER_PAGE_SIZE, GET_FOLDER_CONTENTS, GET_FOLDER_INFO } from "@/pages/folder/folderQueries"
export { default as HomeView } from "@/pages/HomeView"
export { default as RecentView } from "@/pages/recent/RecentView"
export { default as SharedWithMeView } from "@/pages/shared/SharedWithMeView"
export { default as TrashView } from "@/pages/trash/TrashView"
export { HostContext, type FileAction, type Host } from "./host"
export type { Transfer } from "@/lib/transfers"
