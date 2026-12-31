import { useQuery } from "@apollo/client/react"
import { BadgeCheck } from "lucide-react"
import { Link, useLocation } from "react-router-dom"
import { buttonVariants } from "@/components/ui/button"
import { usePermissions } from "@/hooks/usePermissions"
import { cn } from "@/lib/utils"
import { ENTERPRISE_AVAILABLE, LICENSE } from "./licenseQueries"
import { licenseNotice } from "./notice"

/** Says when Enterprise features are locked, or soon will be. Usually it shows nothing. */
export function LicenseBanner({ className }: { className?: string }) {
  const { can, loading } = usePermissions()
  const mine = can("TENANTS_MANAGE")
  const { pathname } = useLocation()
  const { data } = useQuery(LICENSE, { skip: !mine })
  const { data: others } = useQuery(ENTERPRISE_AVAILABLE, {
    skip: loading || mine,
    fetchPolicy: "cache-and-network",
  })
  const text = mine
    ? data && licenseNotice(data.license)
    : others?.enterpriseAvailable === false &&
      "This needs an Enterprise license. Ask whoever runs this server."
  if (!text) return null

  return (
    <div
      role="status"
      className={cn(
        "flex items-center gap-3 rounded-2xl bg-amber-500/10 px-4 py-2.5 text-sm text-amber-700 dark:text-amber-400",
        className
      )}
    >
      <BadgeCheck className="size-4 shrink-0" />
      <p className="min-w-0 flex-1">{text}</p>
      {mine && pathname !== "/admin/license" && (
        <Link
          to="/admin/license"
          className={buttonVariants({ variant: "outline", size: "sm" })}
        >
          License
        </Link>
      )}
    </div>
  )
}
