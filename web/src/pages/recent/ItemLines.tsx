import * as React from "react"
import { useNavigate } from "react-router-dom"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { ItemIcon } from "@/components/custom/ItemIcon"
import { ProcessingText } from "@/components/custom/ProcessingText"
import { DriveOperationManager, type OperationMode } from "@/components/modals/DriveOperationManager"
import { FilePreviewDialog } from "../folder/FilePreviewDialog"
import { ItemContextMenu } from "../folder/ItemContextMenu"
import type { DriveItemNode } from "../folder/FolderViewTypes"
import { ItemName } from "@/components/custom/ItemName"

export interface ItemLine {
  item: DriveItemNode
  /** What happened to it, such as "You opened it 5 minutes ago". */
  note: string
}

/** Files and folders from anywhere, one per line. One click opens them. */
export function ItemLines({ lines, onChanged }: { lines: ItemLine[]; onChanged: () => void }) {
  const navigate = useNavigate()
  const [previewFileId, setPreviewFileId] = React.useState<string | null>(null)
  const [operation, setOperation] = React.useState<{ mode: OperationMode; items: DriveItemNode[] }>({ mode: null, items: [] })

  return (
    <>
      <ul className="flex flex-col">
        {lines.map(({ item, note }) => (
          <ItemContextMenu key={item.id} item={item} onOperation={(mode, items) => setOperation({ mode, items })}>
            <li>
              <button
                type="button"
                onClick={() => (item.type === "FOLDER" ? navigate(`/folder/${item.id}`) : setPreviewFileId(item.id))}
                className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left outline-none transition-colors hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring"
              >
                <ItemIcon type={item.type} name={item.name} mimeType={item.mimeType} color={item.color} thumbnail={item.thumbnail} className="size-6" />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium">
                    <ItemName name={item.name} type={item.type} />
                  </span>
                  <span className="block truncate text-xs text-muted-foreground">
                    <ProcessingText item={item}>{note}</ProcessingText>
                  </span>
                </span>
                <ConfidentialityBadge tag={item.confidentiality} />
              </button>
            </li>
          </ItemContextMenu>
        ))}
      </ul>

      <FilePreviewDialog
        fileId={previewFileId}
        onClose={() => {
          setPreviewFileId(null)
          onChanged() // it was opened just now
        }}
      />
      <DriveOperationManager
        mode={operation.mode}
        items={operation.items}
        onClose={() => setOperation({ mode: null, items: [] })}
        onSuccess={onChanged}
      />
    </>
  )
}
