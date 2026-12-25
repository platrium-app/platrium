import type { SearchFilter, SearchPlace, SearchType } from "@/graphql/graphql"

export const TYPES: { value: SearchType; label: string }[] = [
  { value: "FOLDER", label: "Folders" },
  { value: "DOCUMENT", label: "Documents" },
  { value: "SPREADSHEET", label: "Spreadsheets" },
  { value: "PRESENTATION", label: "Presentations" },
  { value: "PDF", label: "PDFs" },
  { value: "IMAGE", label: "Images" },
  { value: "VIDEO", label: "Videos" },
  { value: "AUDIO", label: "Audio" },
]

export const MODIFIED = [
  { value: "today", label: "Today" },
  { value: "week", label: "Last 7 days" },
  { value: "month", label: "Last 30 days" },
  { value: "year", label: "This year" },
  { value: "lastYear", label: "Last year" },
] as const

export const PLACES: { value: SearchPlace; label: string }[] = [
  { value: "MY_DRIVE", label: "My Drive" },
  { value: "SHARED_WITH_ME", label: "Shared with me" },
]

type Modified = (typeof MODIFIED)[number]["value"]

/** What was chosen in the menus. */
export interface Filters {
  type?: SearchType
  modified?: Modified
  /** A place, or the ID of a shared drive. */
  place?: string
  owner?: { id: string; name: string }
}

function modifiedBetween(modified: Modified) {
  const now = new Date()
  const year = now.getFullYear()
  const daysAgo = (days: number) =>
    new Date(year, now.getMonth(), now.getDate() - days).toISOString()
  switch (modified) {
    case "today":
      return { modifiedFrom: daysAgo(0) }
    case "week":
      return { modifiedFrom: daysAgo(7) }
    case "month":
      return { modifiedFrom: daysAgo(30) }
    case "year":
      return { modifiedFrom: new Date(year, 0).toISOString() }
    case "lastYear":
      return {
        modifiedFrom: new Date(year - 1, 0).toISOString(),
        modifiedBefore: new Date(year, 0).toISOString(),
      }
  }
}

/** The filter to send, or undefined if nothing was chosen. */
export function toSearchFilter(filters: Filters): SearchFilter | undefined {
  const { type, modified, place, owner } = filters
  if (!type && !modified && !place && !owner) return undefined
  const known = PLACES.find((p) => p.value === place)
  return {
    types: type && [type],
    ...(modified && modifiedBetween(modified)),
    place: known?.value,
    driveId: known ? undefined : place,
    ownerId: owner?.id,
  }
}
