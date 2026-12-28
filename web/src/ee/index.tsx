import { lazy } from "react"
import { Building2, ScrollText } from "lucide-react"
import type { Edition } from "@/edition/types"
import { TenantLogin } from "./login/TenantLogin"
import { StorageActions } from "./storage/StorageActions"
import { poolFacts } from "./storage/poolFacts"
import { ChangePoolDialog, PoolMenu } from "./storage/PoolMenu"
import { PoolTenants } from "./storage/PoolTenants"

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
    {
      id: "admin-audit-log",
      label: "Audit Log",
      icon: ScrollText,
      path: "/admin/audit-log",
      group: "Security",
      requires: "AUDIT_MANAGE",
      view: lazy(() => import("./audit/AdminAuditLogView")),
    },
  ],
  StorageActions,
  poolFacts,
  PoolMenu,
  PoolTenants,
  ChangePoolDialog,
  Login: TenantLogin,
}

export default edition
