import * as React from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import { MoreVertical } from "lucide-react"
import { NextPage } from "@/components/custom/NextPage"
import type { FolderViewProps } from "./FolderViewTypes"
import { ItemContextMenu } from "./ItemContextMenu"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { ItemIcon } from "@/components/custom/ItemIcon"
import { ProcessingText } from "@/components/custom/ProcessingText"
import { ItemName } from "@/components/custom/ItemName"
import { KeptMark } from "@/components/custom/KeptMark"
import { useHost } from "@/universal/host"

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

const GAP = 12
const MIN_TILE_WIDTH = 116

/** How many tiles fit next to each other. */
function useColumns(ref: React.RefObject<HTMLElement | null>) {
  const [columns, setColumns] = React.useState(2)
  React.useLayoutEffect(() => {
    if (!ref.current) return
    const observer = new ResizeObserver(([entry]) => {
      const fit = Math.floor(
        (entry.contentRect.width + GAP) / (MIN_TILE_WIDTH + GAP)
      )
      setColumns(Math.min(Math.max(fit, 2), 8))
    })
    observer.observe(ref.current)
    return () => observer.disconnect()
  }, [ref])
  return columns
}

export function FolderContentGridView({
  items,
  next,
  selectedIds,
  onItemClick,
  onItemDoubleClick,
  onItemContextMenu,
  onOperation,
}: FolderViewProps) {
  const { isKept } = useHost()
  const parentRef = React.useRef<HTMLDivElement>(null)
  const columns = useColumns(parentRef)
  const virtualizer = useVirtualizer({
    count: Math.ceil(items.length / columns),
    getScrollElement: () => parentRef.current,
    estimateSize: () => 172,
    gap: GAP,
    overscan: 4,
  })

  return (
    <div ref={parentRef} className="w-full flex-1 overflow-auto py-2">
      <div
        className="relative w-full"
        style={{ height: virtualizer.getTotalSize() }}
      >
        {virtualizer.getVirtualItems().map((row) => (
          <div
            key={row.key}
            data-index={row.index}
            ref={virtualizer.measureElement}
            className="absolute top-0 left-0 grid w-full"
            style={{
              gap: GAP,
              gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))`,
              transform: `translateY(${row.start}px)`,
            }}
          >
            {items
              .slice(row.index * columns, (row.index + 1) * columns)
              .map((item) => {
                const isSelected = selectedIds.has(item.id)
                const selectedItems = items.filter((i) => selectedIds.has(i.id))
                const menuItems = isSelected ? selectedItems : [item]

                return (
                  <ItemContextMenu
                    key={item.id}
                    item={item}
                    selectedItems={menuItems}
                    onOperation={onOperation}
                  >
                    <div
                      data-selection-id={item.id}
                      className={cn(
                        "group relative flex cursor-pointer flex-col items-center justify-between rounded-xl border p-3 text-center transition-all select-none",
                        isSelected
                          ? "border-primary bg-primary/10 shadow-xs ring-2 ring-primary/40"
                          : "border-border/60 bg-card hover:border-primary/50 hover:bg-accent/40"
                      )}
                      onClick={(e) => onItemClick(item, e)}
                      onDoubleClick={() => onItemDoubleClick(item)}
                      onContextMenu={(e) => onItemContextMenu(item, e)}
                    >
                      {/* Item Options Dropdown Button */}
                      <div className="absolute top-1 right-1 z-10 opacity-0 transition-opacity group-hover:opacity-100">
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

                      <div className="mb-2 flex h-24 w-full items-center justify-center overflow-hidden rounded-lg bg-muted/30 transition-colors group-hover:bg-muted/60">
                        <ItemIcon
                          type={item.type}
                          mimeType={item.mimeType}
                          color={item.color}
                          thumbnail={item.thumbnail}
                          className="size-10"
                          thumbnailClassName="size-full"
                        />
                      </div>

                      <div className="w-full">
                        <p className="truncate text-xs font-medium text-foreground">
                          <ItemName name={item.name} type={item.type} />
                          {isKept(item.id) && <KeptMark className="ml-1 inline" />}
                        </p>
                        <p className="mt-0.5 text-[10px] text-muted-foreground">
                          <ProcessingText item={item}>
                            {formatDate(item.updatedAt)}
                          </ProcessingText>
                        </p>
                        <ConfidentialityBadge
                          tag={item.confidentiality}
                          className="mt-1 max-w-full text-[10px]"
                        />
                      </div>
                    </div>
                  </ItemContextMenu>
                )
              })}
          </div>
        ))}
      </div>
      {next && <NextPage key={next.cursor} load={next.load} />}
    </div>
  )
}
