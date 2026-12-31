import { lazy } from "react"
import { Building2, KeyRound, RefreshCw, ScrollText } from "lucide-react"
import type { Edition, EditionAdminPage } from "@/edition/types"
import { enterprisePage } from "./license/enterprisePage"
import { LICENSE_PATH } from "./license/licenseQueries"
import { TenantLogin } from "./login/TenantLogin"
import { samlConnection } from "./saml/saml"
import { StorageActions } from "./storage/StorageActions"
import { poolFacts } from "./storage/poolFacts"
import { ChangePoolDialog, PoolMenu } from "./storage/PoolMenu"
import { PoolTenants } from "./storage/PoolTenants"

/** The pages of Enterprise features. All of them get the banner about the license. */
const featurePages: EditionAdminPage[] = [
  {
    id: "admin-provisioning",
    label: "SCIM Provisioning",
    icon: RefreshCw,
    path: "/admin/provisioning",
    group: "Security",
    requires: "IDP_MANAGE",
    view: lazy(() => import("./provisioning/AdminProvisioningView")),
  },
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
]

const licensePage: EditionAdminPage = {
  id: "admin-license",
  label: "License",
  icon: KeyRound,
  path: LICENSE_PATH,
  group: "Cluster Administration",
  requires: "TENANTS_MANAGE",
  view: lazy(() => import("./license/AdminLicenseView")),
}

/** What the enterprise edition adds to the web app. */
const edition: Edition = {
  adminPages: [...featurePages.map(enterprisePage), licensePage],
  StorageActions,
  poolFacts,
  PoolMenu,
  PoolTenants,
  ChangePoolDialog,
  connectionTypes: [samlConnection],
  Login: TenantLogin,
}

export default edition
