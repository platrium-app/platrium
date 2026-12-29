import type React from "react"
import type { Next } from "@/components/custom/NextPage"
import type { Tag } from "@/components/custom/ConfidentialityBadge"
import type { ItemColor } from "@/graphql/graphql"

export type DriveItemTypeEnum = "FILE" | "FOLDER"

export interface DriveItemNode {
  id: string
  parentId?: string | null
  name: string
  type: DriveItemTypeEnum
  size?: number | null
  mimeType?: string | null
  /** Whether the storage is still taking it in, so opening it has to wait. */
  processing?: boolean
  /** The address of a small picture of it. */
  thumbnail?: string | null
  createdAt: string
  updatedAt: string
  owner?: string
  /** The role it was shared with the user as, when it was. */
  sharedAs?: string
  /** What the current user may do with this item (see lib/capabilities). */
  capabilities?: string[]
  /** A folder's color, the same for everyone. */
  color?: ItemColor | null
  /** How confidential it is, whether because of its own tag or of a folder above. */
  confidentiality?: Tag | null
  /** The tag set on the item itself. */
  ownTagId?: string | null
}

export type DriveOperation = "CREATE_FOLDER" | "RENAME" | "MOVE" | "COPY" | "SHARE" | "TRASH" | "INFO" | "VERSIONS" | "CONFIDENTIALITY"

export type SortField = "name" | "updatedAt" | "size" | "type" | "owner"
export type SortDirection = "asc" | "desc"
export type ViewMode = "list" | "grid"

export interface FolderViewProps {
  items: DriveItemNode[]
  /** Reads more items, if these aren't all. */
  next?: Next
  selectedIds: Set<string>
  onSelectionChange: (selectedIds: Set<string>) => void
  onItemClick: (item: DriveItemNode, e: React.MouseEvent) => void
  onItemDoubleClick: (item: DriveItemNode) => void
  onItemContextMenu: (item: DriveItemNode, e: React.MouseEvent) => void
  sortField: SortField
  sortDirection: SortDirection
  onSortChange: (field: SortField) => void
  onOperation?: (mode: DriveOperation, items: DriveItemNode[]) => void
  /** What the `owner` column holds, when it is not the owner. */
  ownerLabel?: string
}
