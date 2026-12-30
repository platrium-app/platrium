import * as React from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import { MoreVertical } from "lucide-react"
import { NextPage } from "@/components/custom/NextPage"
import type { FolderViewProps } from "./FolderViewTypes"
import { ItemContextMenu } from "./ItemContextMenu"
import { Button } from "@/components/ui/button"
import { PLAIN_FOLDER } from "@/lib/colors"
import { fileKind } from "@/lib/fileKinds"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { ItemIcon } from "@/components/custom/ItemIcon"
import { ProcessingText } from "@/components/custom/ProcessingText"
import { ItemName } from "@/components/custom/ItemName"
import { KeptMark } from "@/components/custom/KeptMark"
import { Tile, TILE_GAP, TILE_ICON, TILE_WIDTH } from "@/components/custom/Tile"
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

/** How many tiles fit next to each other. */
function useColumns(ref: React.RefObject<HTMLElement | null>) {
  const [columns, setColumns] = React.useState(2)
  React.useLayoutEffect(() => {
    if (!ref.current) return
    const observer = new ResizeObserver(([entry]) => {
      const fit = Math.floor(
        (entry.contentRect.width + TILE_GAP) / (TILE_WIDTH + TILE_GAP)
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
    estimateSize: () => 130,
    gap: TILE_GAP,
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
              gap: TILE_GAP,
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
                    <Tile
                      data-selection-id={item.id}
                      color={
                        item.type === "FOLDER"
                          ? (item.color ?? PLAIN_FOLDER)
                          : fileKind(item.name, item.mimeType).color
                      }
                      title={<ItemName name={item.name} type={item.type} />}
                      note={
                        <ProcessingText item={item}>
                          {formatDate(item.updatedAt)}
                        </ProcessingText>
                      }
                      mark={isKept(item.id) && <KeptMark />}
                      badge={
                        item.confidentiality && (
                          <ConfidentialityBadge
                            tag={item.confidentiality}
                            className="max-w-full text-[11px]"
                          />
                        )
                      }
                      selected={isSelected}
                      onClick={(e) => onItemClick(item, e)}
                      onDoubleClick={() => onItemDoubleClick(item)}
                      onContextMenu={(e) => onItemContextMenu(item, e)}
                    >
                      <ItemIcon
                        type={item.type}
                        name={item.name}
                        mimeType={item.mimeType}
                        color={item.color}
                        thumbnail={item.thumbnail}
                        className={TILE_ICON}
                        thumbnailClassName="size-full rounded-none"
                      />
                      <Button
                        variant="secondary"
                        size="icon"
                        aria-label={`Actions for ${item.name}`}
                        className="absolute top-2 right-2 z-10 size-7 bg-background/80 opacity-0 backdrop-blur-md transition-opacity group-hover/tile:opacity-100 focus-visible:opacity-100"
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
                        <MoreVertical className="size-3.5" />
                      </Button>
                    </Tile>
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
