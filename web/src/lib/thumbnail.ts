/** The address of a file's thumbnail, if it has one. A new version has another address. */
export function thumbnailOf(item: {
  id: string
  versionId?: string
  hasThumbnail?: boolean
}): string | null {
  if (!item.hasThumbnail || !item.versionId) return null
  return `/api/files/thumbnail?${new URLSearchParams({ file_id: item.id, version_id: item.versionId })}`
}
