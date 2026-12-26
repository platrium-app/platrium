import { lazy } from "react"
import { Building2 } from "lucide-react"
import type { Edition } from "@/edition/types"
import { TenantLogin } from "./login/TenantLogin"

/** What the enterprise edition adds to the web app. */
const edition: Edition = {
  adminPages: [
    {
      id: "admin-tenants",
      label: "Tenants",
      icon: Building2,
      path: "/admin/tenants",
      group: "Cluster Administration",
      requires: "TENANTS_MANAGE",
      view: lazy(() => import("./tenants/AdminTenantsView")),
    },
  ],
  Login: TenantLogin,
}

export default edition
