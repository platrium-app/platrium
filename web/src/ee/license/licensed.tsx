import type { ComponentType } from "react"
import { LicenseBanner } from "./LicenseBanner"

/** Puts the banner above a page of an Enterprise feature. */
export function licensed(View: ComponentType): ComponentType {
  return function LicensedView() {
    return (
      <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
        <LicenseBanner className="mx-1 mt-1 mb-3 shrink-0" />
        <div className="flex min-h-0 w-full flex-1 flex-col">
          <View />
        </div>
      </div>
    )
  }
}
