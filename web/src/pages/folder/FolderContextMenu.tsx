import React from "react"
import { FolderPlus, FileUp, FolderUp, Info } from "lucide-react"
import { type DriveOperation, type DriveItemNode } from "./FolderViewTypes"
import {
    ContextMenu,
    ContextMenuContent,
    ContextMenuGroup,
    ContextMenuItem,
    ContextMenuSeparator,
    ContextMenuTrigger,
} from "@/components/ui/context-menu"
import { useUpload } from "@/contexts/UploadContext"

export interface FolderContextMenuProps {
    children: React.ReactNode
    folder: DriveItemNode
    /** Whether the user may add things here. */
    canCreate?: boolean
    onOperation?: (mode: DriveOperation, items: DriveItemNode[]) => void
}

export function FolderContextMenu({ children, folder, canCreate = true, onOperation }: FolderContextMenuProps) {
    const { triggerUpload, triggerFolderUpload } = useUpload()

    return (
        <ContextMenu>
            <ContextMenuTrigger className="flex min-h-full w-full flex-1 flex-col outline-none">
                {children}
            </ContextMenuTrigger>
            <ContextMenuContent className="w-64">
                {canCreate && (
                    <>
                        <ContextMenuGroup>
                            <ContextMenuItem onClick={() => onOperation?.("CREATE_FOLDER", [])}>
                                <FolderPlus className="mr-2 h-4 w-4" />
                                <span>New Folder</span>
                            </ContextMenuItem>
                        </ContextMenuGroup>
                        <ContextMenuSeparator />
                        <ContextMenuGroup>
                            <ContextMenuItem onClick={() => triggerUpload(folder.id)}>
                                <FileUp className="mr-2 h-4 w-4" />
                                <span>Upload File</span>
                            </ContextMenuItem>
                            <ContextMenuItem onClick={() => triggerFolderUpload(folder.id)}>
                                <FolderUp className="mr-2 h-4 w-4" />
                                <span>Upload Folder</span>
                            </ContextMenuItem>
                        </ContextMenuGroup>
                        <ContextMenuSeparator />
                    </>
                )}
                <ContextMenuItem onClick={() => onOperation?.("INFO", [folder])}>
                    <Info className="mr-2 h-4 w-4" />
                    <span>{folder.parentId ? "Folder Information" : "Drive Information"}</span>
                </ContextMenuItem>
            </ContextMenuContent>
        </ContextMenu>
    )
}
