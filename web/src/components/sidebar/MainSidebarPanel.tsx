import * as React from "react"
import { useLocation, useNavigate } from "react-router-dom"
import { useApolloClient } from "@apollo/client/react"
import { graphql } from "@/graphql"
import {
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import {
  ChevronRight,
  ChevronDown,
  FolderRoot,
  CircleAlertIcon,
} from "lucide-react"
import { FilesystemTree } from "@/components/custom/FilesystemTreeView"
import { StorageRing } from "@/components/storage/StorageRing"
import { Spinner } from "@/components/ui/spinner"
import { useDrives, useStorageUpdates } from "@/pages/drives/useDrives"
import { NavSection } from "./NavSection"
import { MAIN_NAV, SHARED_DRIVES_ENTRY } from "./nav-config"

export type FolderNode = {
  id: string
  parentId: string | null
  name: string
  hasChildren: boolean
  icon?: React.ElementType
  detail?: React.ReactNode
  isLoading?: boolean
}

/* Graph QL Queries */
const GET_SUBFOLDERS = graphql(`
  query GetSubfoldersSidebar($folderId: ID!) {
    folderContents(folderId: $folderId, first: 100) {
      edges {
        node {
          id
          name
          type
        }
      }
    }
  }
`)

type FolderContentsResult = {
  folderContents?: {
    edges?:
    { node?: { id: string; name: string; type: string } | null }[] | null
  } | null
}

const toNode = (drive: ReturnType<typeof useDrives>["drives"][number]): FolderNode => ({
  id: drive.id,
  parentId: null,
  name: drive.name,
  hasChildren: true,
  icon: FolderRoot,
  detail: drive.driveMetadata && <StorageRing storage={drive.driveMetadata} />,
})

/** The everyday sidebar: navigation, and the drives tree. */
export function MainSidebarPanel() {
  const navigate = useNavigate()
  const location = useLocation()

  const [expandedSharedDrives, setExpandedSharedDrives] = React.useState(true)

  const drives = useDrives()
  useStorageUpdates()
  const { loading, error } = drives
  const privateDrives = drives.privateDrives.map(toNode)
  const sharedDrives = drives.sharedDrives.map(toNode)

  const apolloClient = useApolloClient()

  // Helper function for the generic tree
  const getChildren = React.useCallback(
    async (parentId: string) => {
      try {
        const result = await apolloClient.query({
          query: GET_SUBFOLDERS,
          variables: { folderId: parentId },
        })

        const children: FolderNode[] = []
          ; (result.data as FolderContentsResult).folderContents?.edges?.forEach(
            (edge) => {
              if (edge?.node && edge.node.type === "FOLDER") {
                children.push({
                  id: edge.node.id,
                  parentId,
                  name: edge.node.name,
                  hasChildren: true, // We don't know, so assume true to show chevron
                })
              }
            }
          )
        return children
      } catch (err) {
        console.error("Failed to fetch subfolders", err)
        return []
      }
    },
    [apolloClient]
  )

  return (
    <SidebarContent>
      {MAIN_NAV.map((section) => (
        <NavSection key={section.label ?? ""} {...section} />
      ))}

      {/* Unified Drives Group */}
      <SidebarGroup className="min-h-0 flex-1 overflow-hidden">
        <SidebarGroupLabel>Drives</SidebarGroupLabel>
        <SidebarGroupContent className="no-scrollbar min-h-0 flex-1 overflow-y-auto">
          <SidebarMenu className="group/tree">
            {/* 1. My Drive */}
            {loading ? (
              <div className="flex items-center gap-2 px-3 text-sm text-muted-foreground">
                <Spinner />
                Loading drives
              </div>
            ) : error ? (
              <div className="flex items-center gap-2 px-3 text-sm text-destructive">
                <CircleAlertIcon className="size-4" />
                Failed to Load Drives
              </div>
            ) : (
              <FilesystemTree
                nodes={privateDrives}
                getChildren={getChildren}
                activeId={location.pathname.split("/").pop()}
                onSelect={(id) => navigate(`/folder/${id}`)}
              />
            )}

            {/* 2. Shared Drives: always shown; the label opens the list, the chevron expands it */}
            <SidebarMenuItem>
              <SidebarMenuButton
                isActive={location.pathname === SHARED_DRIVES_ENTRY.path}
                onClick={() => {
                  setExpandedSharedDrives(true)
                  navigate(SHARED_DRIVES_ENTRY.path)
                }}
                style={{ paddingLeft: "8px" }}
              >
                <span
                  role="button"
                  aria-label={
                    expandedSharedDrives
                      ? "Collapse shared drives"
                      : "Expand shared drives"
                  }
                  className="flex-shrink-0 cursor-pointer"
                  onClick={(e) => {
                    e.stopPropagation()
                    setExpandedSharedDrives((prev) => !prev)
                  }}
                >
                  {expandedSharedDrives ? (
                    <ChevronDown className="size-4" />
                  ) : (
                    <ChevronRight className="size-4" />
                  )}
                </span>
                <SHARED_DRIVES_ENTRY.icon className="size-4 flex-shrink-0" />
                <span className="truncate">{SHARED_DRIVES_ENTRY.label}</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
            {expandedSharedDrives && sharedDrives.length > 0 && (
              <ul className="relative flex w-full min-w-0 flex-col gap-0.5">
                <div
                  className="pointer-events-none absolute top-0 bottom-0 z-10 w-px bg-sidebar-border opacity-0 transition-opacity duration-200 group-hover/tree:opacity-100"
                  style={{ left: "16px" }}
                />
                <FilesystemTree
                  nodes={sharedDrives}
                  getChildren={getChildren}
                  activeId={location.pathname.split("/").pop()}
                  onSelect={(id) => navigate(`/folder/${id}`)}
                  level={1}
                />
              </ul>
            )}
          </SidebarMenu>
        </SidebarGroupContent>
      </SidebarGroup>

    </SidebarContent>
  )
}
