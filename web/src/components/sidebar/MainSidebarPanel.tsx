import { useLocation, useNavigate } from "react-router-dom"
import {
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
} from "@/components/ui/sidebar"
import { FolderRoot, CircleAlertIcon } from "lucide-react"
import {
  FilesystemTree,
  type FileTreeNode,
} from "@/components/custom/FilesystemTreeView"
import { StorageRing } from "@/components/storage/StorageRing"
import { Spinner } from "@/components/ui/spinner"
import { useDrives, useStorageUpdates } from "@/pages/drives/useDrives"
import { NavSection } from "./NavSection"
import { MAIN_NAV, SHARED_DRIVES_ENTRY } from "./nav-config"

const toNode = (
  drive: ReturnType<typeof useDrives>["drives"][number]
): FileTreeNode => ({
  id: drive.id,
  name: drive.name,
  icon: FolderRoot,
  detail: drive.driveMetadata && <StorageRing storage={drive.driveMetadata} />,
})

/** The everyday sidebar: navigation, and the drives tree. */
export function MainSidebarPanel() {
  const navigate = useNavigate()
  const { pathname } = useLocation()

  const { loading, error, privateDrives, sharedDrives } = useDrives()
  useStorageUpdates()

  // The shared drives are always listed. Their row opens the page with all of them.
  const sharedPath = SHARED_DRIVES_ENTRY.path
  const nodes: FileTreeNode[] = [
    ...privateDrives.map(toNode),
    {
      id: sharedPath,
      name: SHARED_DRIVES_ENTRY.label,
      icon: SHARED_DRIVES_ENTRY.icon,
      children: sharedDrives.map(toNode),
    },
  ]

  return (
    <SidebarContent>
      {MAIN_NAV.map((section) => (
        <NavSection key={section.label ?? ""} {...section} />
      ))}

      <SidebarGroup className="min-h-0 flex-1 overflow-hidden">
        <SidebarGroupLabel>Drives</SidebarGroupLabel>
        <SidebarGroupContent className="flex min-h-0 flex-1 flex-col">
          {loading ? (
            <div className="flex items-center gap-2 px-3 text-sm text-muted-foreground">
              <Spinner />
              Loading drives
            </div>
          ) : (
            error && (
              <div className="flex items-center gap-2 px-3 text-sm text-destructive">
                <CircleAlertIcon className="size-4" />
                Failed to Load Drives
              </div>
            )
          )}
          <FilesystemTree
            className="no-scrollbar min-h-0 flex-1 overflow-y-auto"
            nodes={nodes}
            expanded={[sharedPath]}
            activeId={
              pathname === sharedPath ? sharedPath : pathname.split("/").pop()
            }
            onSelect={(id) =>
              navigate(id === sharedPath ? sharedPath : `/folder/${id}`)
            }
          />
        </SidebarGroupContent>
      </SidebarGroup>
    </SidebarContent>
  )
}
