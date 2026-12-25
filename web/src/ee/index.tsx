import type { Edition } from "@/edition/types"
import { TenantLogin } from "./login/TenantLogin"

/** What the enterprise edition adds to the web app. */
const edition: Edition = {
  adminPages: [],
  Login: TenantLogin,
}

export default edition
