import { ArrowLeft } from "lucide-react"
import { useNavigate } from "react-router-dom"
import {
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { NavSection } from "./NavSection"
import { ADMIN_NAV } from "./nav-config"
import { getLastAppLocation } from "./lastAppLocation"

/** The sidebar inside the admin console. */
export function AdminSidebarPanel() {
  const navigate = useNavigate()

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

      {ADMIN_NAV.map((section) => (
        <NavSection key={section.label} {...section} />
      ))}
    </SidebarContent>
  )
}
