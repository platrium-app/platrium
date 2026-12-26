import {
  MoreVertical,
} from "lucide-react"
import type { FolderViewProps } from "./FolderViewTypes"
import { ItemContextMenu } from "./ItemContextMenu"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { ItemIcon } from "@/components/custom/ItemIcon"
import { ProcessingText } from "@/components/custom/ProcessingText"
import { ItemName } from "@/components/custom/ItemName"

function formatDate(dateStr?: string): string {
  if (!dateStr) return ""
  try {
    const d = new Date(dateStr)
    return d.toLocaleDateString("en-US", {
      month: "short",
      day: "numeric",
    })
  } catch {
    return dateStr
  }
}

export function FolderContentGridView({
  items,
  selectedIds,
  onItemClick,
  onItemDoubleClick,
  onItemContextMenu,
  onOperation,
}: FolderViewProps) {
  return (
    <div className="w-full flex-1 overflow-auto py-2">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6 xl:grid-cols-8">
        {items.map((item) => {
          const isSelected = selectedIds.has(item.id)
          const selectedItems = items.filter(i => selectedIds.has(i.id))
          const menuItems = isSelected ? selectedItems : [item]

          return (
            <ItemContextMenu key={item.id} item={item} selectedItems={menuItems} onOperation={onOperation}>
              <div
                data-selection-id={item.id}
                className={cn(
                  "group relative flex flex-col items-center justify-between rounded-xl border p-3 text-center transition-all cursor-pointer select-none",
                  isSelected
                    ? "border-primary bg-primary/10 ring-2 ring-primary/40 shadow-xs"
                    : "border-border/60 bg-card hover:border-primary/50 hover:bg-accent/40"
                )}
                onClick={(e) => onItemClick(item, e)}
                onDoubleClick={() => onItemDoubleClick(item)}
                onContextMenu={(e) => onItemContextMenu(item, e)}
              >
                {/* Item Options Dropdown Button */}
                <div className="absolute right-1 top-1 opacity-0 group-hover:opacity-100 transition-opacity z-10">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-6 p-0"
                    onClick={(e) => {
                      e.stopPropagation()
                      e.currentTarget.dispatchEvent(
                        new MouseEvent("contextmenu", {
                          bubbles: true,
                          clientX: e.clientX,
                          clientY: e.clientY,
                        })
                      )
                    }}
                  >
                    <MoreVertical className="size-3.5 text-muted-foreground" />
                  </Button>
                </div>

                <div className="mb-2 mt-1 flex size-14 items-center justify-center rounded-lg bg-muted/30 group-hover:bg-muted/60 transition-colors">
                  <ItemIcon type={item.type} mimeType={item.mimeType} color={item.color} className="size-10" />
                </div>

                <div className="w-full">
                  <p className="truncate text-xs font-medium text-foreground">
                    <ItemName name={item.name} type={item.type} />
                  </p>
                  <p className="mt-0.5 text-[10px] text-muted-foreground">
                    <ProcessingText item={item}>{formatDate(item.updatedAt)}</ProcessingText>
                  </p>
                  <ConfidentialityBadge tag={item.confidentiality} className="mt-1 max-w-full text-[10px]" />
                </div>
              </div>
            </ItemContextMenu>
          )
        })}
      </div>
    </div>
  )
}
