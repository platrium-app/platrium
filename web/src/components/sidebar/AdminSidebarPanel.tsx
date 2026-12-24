import { ArrowLeft } from "lucide-react"
import { useNavigate } from "react-router-dom"
import {
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { NavSection } from "./NavSection"
import { usePermissions } from "@/hooks/usePermissions"
import {
  ADMIN_CLUSTER_NAV_ITEMS,
  ADMIN_FILES_NAV_ITEMS,
  ADMIN_NAV_ITEMS,
  ADMIN_SIGN_IN_NAV_ITEMS,
} from "./nav-config"
import { getLastAppLocation } from "./lastAppLocation"

/** The sidebar inside the admin console. */
export function AdminSidebarPanel() {
  const navigate = useNavigate()
  const { can } = usePermissions()

  return (
    <SidebarContent>
      <SidebarGroup>
        <SidebarGroupContent>
          <SidebarMenu>
            <SidebarMenuItem>
              <SidebarMenuButton onClick={() => navigate(getLastAppLocation())}>
                <ArrowLeft />
                <span>Back to Platrium</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarGroupContent>
      </SidebarGroup>

      <SidebarGroup>
        <SidebarGroupLabel>Users &amp; Groups</SidebarGroupLabel>
        <SidebarGroupContent>
          <NavSection items={ADMIN_NAV_ITEMS} />
        </SidebarGroupContent>
      </SidebarGroup>

      <SidebarGroup>
        <SidebarGroupLabel>Auth & Directory Sync</SidebarGroupLabel>
        <SidebarGroupContent>
          <NavSection items={ADMIN_SIGN_IN_NAV_ITEMS} />
        </SidebarGroupContent>
      </SidebarGroup>

      <SidebarGroup>
        <SidebarGroupLabel>Files</SidebarGroupLabel>
        <SidebarGroupContent>
          <NavSection items={ADMIN_FILES_NAV_ITEMS} />
        </SidebarGroupContent>
      </SidebarGroup>

      {ADMIN_CLUSTER_NAV_ITEMS.some((i) => !i.requires || can(i.requires)) && (
        <SidebarGroup>
          <SidebarGroupLabel>Cluster Administration</SidebarGroupLabel>
          <SidebarGroupContent>
            <NavSection items={ADMIN_CLUSTER_NAV_ITEMS} />
          </SidebarGroupContent>
        </SidebarGroup>
      )}
    </SidebarContent>
  )
}
