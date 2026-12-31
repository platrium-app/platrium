import { KeyRound } from "lucide-react"
import { Link, useLocation } from "react-router-dom"
import { buttonVariants } from "@/components/ui/button"
import { cn } from "@/lib/utils"
import { LICENSE_PATH } from "./licenseQueries"
import { useLicenseNotice } from "./notice"

/** Says when Enterprise features are locked, or soon will be. Usually it shows nothing. */
export function LicenseBanner({ className }: { className?: string }) {
  const notice = useLicenseNotice()
  const { pathname } = useLocation()
  if (!notice) return null

  return (
    <div
      role="status"
      className={cn(
        "flex items-center gap-3 rounded-2xl bg-amber-500/10 px-4 py-2.5 text-sm text-amber-700 dark:text-amber-400",
        className
      )}
    >
      <KeyRound className="size-4 shrink-0" />
      <p className="min-w-0 flex-1">{notice.text}</p>
      {notice.action && pathname !== LICENSE_PATH && (
        <Link
          to={LICENSE_PATH}
          className={buttonVariants({ variant: "outline", size: "sm" })}
        >
          {notice.action}
        </Link>
      )}
    </div>
  )
}
