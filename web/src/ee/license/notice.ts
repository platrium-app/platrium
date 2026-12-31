import { useQuery } from "@apollo/client/react"
import { usePermissions } from "@/hooks/usePermissions"
import { formatDate } from "@/lib/format"
import { ENTERPRISE_AVAILABLE, LICENSE, type License } from "./licenseQueries"

const PART_OF = "This feature is part of Platrium Enterprise Edition."

export type LicenseNotice = {
  /** Whether Enterprise features can't be set up. */
  locked: boolean
  text: string
  /** What the link to the License page says. Missing for those who can't open it. */
  action?: string
}

/** What to say about the license wherever there is an Enterprise feature, or null if all is well. */
export function useLicenseNotice(): LicenseNotice | null {
  const { can, loading } = usePermissions()
  const manages = can("TENANTS_MANAGE")
  const { data } = useQuery(LICENSE, { skip: !manages })
  const { data: others } = useQuery(ENTERPRISE_AVAILABLE, {
    skip: loading || manages,
    fetchPolicy: "cache-and-network",
  })
  if (manages) return data ? noticeOf(data.license) : null
  return others?.enterpriseAvailable === false
    ? { locked: true, text: `${PART_OF} Ask whoever runs this server.` }
    : null
}

function noticeOf({
  state,
  terms,
  users,
  locksAt,
}: License): LicenseNotice | null {
  const what = terms?.trial ? "trial" : "license"
  const tooMany = `This server has ${users} users, but its license allows ${terms?.maxUsers}.`
  const notice = (locked: boolean, text: string) => ({
    locked,
    text,
    action: "Manage license",
  })
  switch (state) {
    case "NONE":
      return { locked: true, text: PART_OF, action: "Get license" }
    case "INVALID":
      return notice(true, `${PART_OF} The license of this server isn't valid.`)
    case "ENDED":
      return notice(true, `${PART_OF} The ${what} of this server has ended.`)
    case "OVER_LIMIT":
      return notice(true, `${tooMany} Add users to change Enterprise features.`)
  }
  if (locksAt) {
    return notice(
      false,
      `${tooMany} Add users by ${formatDate(locksAt)} to keep changing Enterprise features.`
    )
  }
  if (state === "ENDING" || terms?.trial) {
    return notice(
      false,
      `Your Platrium Enterprise Edition ${what} ends on ${formatDate(terms?.endsAt)}.`
    )
  }
  return null
}
