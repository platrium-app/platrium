import type { EditionAdminPage } from "@/edition/types"
import { LicenseBanner } from "./LicenseBanner"

/** The admin page of an Enterprise feature, with the banner above it. */
export function enterprisePage({
  view: View,
  ...page
}: EditionAdminPage): EditionAdminPage {
  const view = () => (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <LicenseBanner className="mx-1 mt-1 mb-3 shrink-0" />
      <div className="flex min-h-0 w-full flex-1 flex-col">
        <View />
      </div>
    </div>
  )
  return { ...page, view }
}
