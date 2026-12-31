import { formatDate } from "@/lib/format"
import type { License } from "./licenseQueries"

/** What administrators should know about the license, or null if all is well. */
export function licenseNotice({ state, terms, users, locksAt }: License) {
  const what = terms?.trial ? "trial" : "license"
  switch (state) {
    case "NONE":
      return "Enterprise features need a license."
    case "INVALID":
      return "The license can't be used, so Enterprise features are locked."
    case "ENDED":
      return `The ${what} has ended, so Enterprise features are locked.`
    case "OVER_LIMIT":
      return `${users} users, but the license allows ${terms?.maxUsers}. Enterprise features are locked.`
  }
  if (locksAt) {
    return `${users} users, but the license allows ${terms?.maxUsers}. Enterprise features lock on ${formatDate(locksAt)}.`
  }
  if (state === "ENDING" || terms?.trial) {
    return `The ${what} ends on ${formatDate(terms?.endsAt)}.`
  }
  return null
}
