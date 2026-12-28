import type { ComponentProps, ReactNode } from "react"
import { useNavigate } from "react-router-dom"
import {
  Sidebar,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuItem,
  SidebarRail,
} from "@/components/ui/sidebar"
import { NavUser } from "@/components/custom/SignedInUserControl"
import PlatriumLogo from "@/assets/PlatriumLogo"
import { useAuth } from "@/contexts/AuthContext"
import { usePermissions } from "@/hooks/usePermissions"

/** The parts of the sidebar that stay put: the logo on top, the signed-in user at the bottom. */
export function SidebarShell({
  children,
  header,
  footer,
  ...props
}: ComponentProps<typeof Sidebar> & {
  children: ReactNode
  /** In place of the part with the logo. */
  header?: ReactNode
  /** In place of the user's menu. */
  footer?: ReactNode
}) {
  const navigate = useNavigate()
  const { user } = useAuth()
  const { me } = usePermissions()

  return (
    <Sidebar {...props}>
      {header ?? (
        <SidebarHeader>
          <SidebarMenu>
            <SidebarMenuItem className="flex items-center">
              <div
                className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 px-2 py-2"
                onClick={() => navigate("/home")}
              >
                <div className="flex shrink-0 items-center justify-center">
                  <PlatriumLogo className="!size-8" />
                </div>
                <div className="grid flex-1 text-left text-sm leading-tight">
                  <span className="truncate font-medium">Platrium</span>
                  <span className="truncate text-xs text-muted-foreground">{me?.tenantName}</span>
                </div>
              </div>
            </SidebarMenuItem>
          </SidebarMenu>
        </SidebarHeader>
      )}

      {children}

      <SidebarFooter>
        {footer ??
          (user && (
            <NavUser
              user={{
                name: user.display_name || user.email.split("@")[0] || "User",
                email: user.email,
                avatar: "",
              }}
            />
          ))}
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
