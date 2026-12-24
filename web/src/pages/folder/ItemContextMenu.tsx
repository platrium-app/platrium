import React from "react"
import { Download, Share2, UserCog, Pencil, Trash2, Info, ArrowUpDown, FileUp, History } from "lucide-react"
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@/components/ui/context-menu"
import type { DriveItemNode, DriveOperation } from "./FolderViewTypes"
import { allCan, canTrash, isSharedDriveRoot } from "@/lib/capabilities"
import { ConfidentialityMenuItem } from "./ConfidentialityMenuItem"
import { FolderColorMenu } from "./FolderColorMenu"
import { canDownloadItems, downloadItems } from "@/lib/utils"

export interface ItemContextMenuProps {
  children: React.ReactNode
  item: DriveItemNode
  selectedItems?: DriveItemNode[]
  onOperation?: (mode: DriveOperation, items: DriveItemNode[]) => void
}

export function ItemContextMenu({ children, item, selectedItems = [item], onOperation }: ItemContextMenuProps) {
  const isFolder = item.type === "FOLDER"
  const isMulti = selectedItems.length > 1
  const allFiles = selectedItems.every(i => i.type === "FILE")
  // What the server says this user may do. Hidden actions would be refused anyway.
  const canDownload = allCan(selectedItems, "DOWNLOAD")
  const canDownloadAny = canDownloadItems(selectedItems)
  const canShare = !isMulti && allCan(selectedItems, "SHARE")
  const manageAccess = canShare && isSharedDriveRoot(selectedItems[0])
  const canRename = !isMulti && allCan(selectedItems, "EDIT")
  const canMove = allCan(selectedItems, "MOVE")
  const canCopy = !isMulti && allFiles && canDownload

  return (
    <ContextMenu>
      <ContextMenuTrigger render={children as React.ReactElement} />
      <ContextMenuContent className="w-48">
        {canDownloadAny && (
          <ContextMenuItem onClick={() => downloadItems(selectedItems)}>
            <Download className="size-4 text-muted-foreground" />
            <span>Download</span>
          </ContextMenuItem>
        )}
        {canShare && (
          <ContextMenuItem onClick={() => onOperation?.("SHARE", selectedItems)}>
            {manageAccess ? <UserCog className="size-4 text-muted-foreground" /> : <Share2 className="size-4 text-muted-foreground" />}
            <span>{manageAccess ? "Manage access" : "Share"}</span>
          </ContextMenuItem>
        )}

        {canRename && (
          <ContextMenuItem onClick={() => onOperation?.("RENAME", selectedItems)}>
            <Pencil className="size-4 text-muted-foreground" />
            <span>Rename</span>
          </ContextMenuItem>
        )}

        {canMove && (
          <ContextMenuItem onClick={() => onOperation?.("MOVE", selectedItems)}>
            <ArrowUpDown className="size-4 text-muted-foreground" />
            <span>Move</span>
          </ContextMenuItem>
        )}

        {canCopy && (
          <ContextMenuItem onClick={() => onOperation?.("COPY", selectedItems)}>
            <FileUp className="size-4 text-muted-foreground" />
            <span>Make a copy</span>
          </ContextMenuItem>
        )}

        {allCan(selectedItems, "EDIT") && selectedItems.every((i) => i.type === "FOLDER" && i.parentId) && (
          <FolderColorMenu folders={selectedItems} />
        )}
        {canRename && <ConfidentialityMenuItem onClick={() => onOperation?.("CONFIDENTIALITY", selectedItems)} />}

        <ContextMenuSeparator />
        {!isMulti && (
          <ContextMenuItem onClick={() => onOperation?.("INFO", selectedItems)}>
            <Info className="size-4 text-muted-foreground" />
            <span>{isFolder ? "Folder Information" : "Information"}</span>
          </ContextMenuItem>
        )}
        {!isMulti && !isFolder && (
          <ContextMenuItem onClick={() => onOperation?.("VERSIONS", selectedItems)}>
            <History className="size-4 text-muted-foreground" />
            <span>Version history</span>
          </ContextMenuItem>
        )}
        {canTrash(selectedItems) && (
          <ContextMenuItem variant="destructive" onClick={() => onOperation?.("TRASH", selectedItems)}>
            <Trash2 className="size-4" />
            <span>Delete</span>
          </ContextMenuItem>
        )}
      </ContextMenuContent>
    </ContextMenu>
  )
}
