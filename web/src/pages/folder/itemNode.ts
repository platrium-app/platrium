import type { ItemColor } from "@/graphql/graphql"
import type { Tag } from "@/components/custom/ConfidentialityBadge"
import { thumbnailOf } from "@/lib/thumbnail"
import type { DriveItemNode } from "./FolderViewTypes"

/** What the lists ask the server about an item. */
interface ItemFields {
  id: string
  parentId?: string | null
  name: string
  type: string
  myCapabilities?: string[] | null
  createdAt: unknown
  updatedAt: unknown
  confidentiality?: Tag | null
  ownConfidentiality?: { id: string } | null
  color?: ItemColor | null
  size?: unknown
  mimeType?: string | null
  processing?: boolean
  versionId?: string
  hasThumbnail?: boolean
}

/** Turns an item of the API into a row of a list. */
export function toItemNode(item: ItemFields): DriveItemNode {
  return {
    id: item.id,
    parentId: item.parentId ?? null,
    name: item.name,
    type: item.type === "FILE" ? "FILE" : "FOLDER",
    size: item.size != null ? Number(item.size) : null,
    mimeType: item.mimeType ?? null,
    processing: item.processing ?? false,
    thumbnail: thumbnailOf(item),
    createdAt: item.createdAt as string,
    updatedAt: item.updatedAt as string,
    capabilities: item.myCapabilities ?? [],
    color: item.color ?? null,
    confidentiality: item.confidentiality ?? null,
    ownTagId: item.ownConfidentiality?.id ?? null,
  }
}
