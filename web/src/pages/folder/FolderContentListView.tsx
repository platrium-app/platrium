import * as React from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import {
    ChevronUp,
    ChevronDown,
    MoreVertical,
} from "lucide-react"
import type { FolderViewProps, SortField } from "./FolderViewTypes"
import { ItemContextMenu } from "./ItemContextMenu"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { ItemIcon } from "@/components/custom/ItemIcon"
import { ProcessingText } from "@/components/custom/ProcessingText"
import { NextPage } from "@/components/custom/NextPage"
import { formatBytes } from "@/lib/format"
import { ItemName } from "@/components/custom/ItemName"
import { KeptMark } from "@/components/custom/KeptMark"
import { useHost } from "@/universal/host"

function formatDate(dateStr?: string): string {
    if (!dateStr) return "--"
    try {
        const d = new Date(dateStr)
        return d.toLocaleDateString("en-US", {
            month: "short",
            day: "numeric",
            year: "numeric",
        })
    } catch {
        return dateStr
    }
}

export function FolderContentListView({
    items,
    next,
    selectedIds,
    onItemClick,
    onItemDoubleClick,
    onItemContextMenu,
    sortField,
    sortDirection,
    onSortChange,
    onOperation,
    ownerLabel = "Owner",
}: FolderViewProps) {
    const { isKept } = useHost()
    const parentRef = React.useRef<HTMLDivElement>(null)

    const rowVirtualizer = useVirtualizer({
        count: items.length,
        getScrollElement: () => parentRef.current,
        estimateSize: () => 48,
        overscan: 10,
    })

    const renderSortArrow = (field: SortField) => {
        if (sortField !== field) return null
        return sortDirection === "asc" ? (
            <ChevronUp className="size-3.5 inline ml-1" />
        ) : (
            <ChevronDown className="size-3.5 inline ml-1" />
        )
    }

    return (
        <div className="flex flex-1 w-full flex-col overflow-hidden">
            {/* Table Header */}
            <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
                <div
                    className="col-span-5 flex cursor-pointer items-center transition-colors hover:text-foreground"
                    onClick={() => onSortChange("name")}
                >
                    <span>Name</span>
                    {renderSortArrow("name")}
                </div>
                <div
                    className="col-span-2 hidden cursor-pointer items-center transition-colors hover:text-foreground sm:flex"
                    onClick={() => onSortChange("owner")}
                >
                    <span>{ownerLabel}</span>
                    {renderSortArrow("owner")}
                </div>
                <div
                    className="col-span-2 hidden cursor-pointer items-center transition-colors hover:text-foreground md:flex"
                    onClick={() => onSortChange("updatedAt")}
                >
                    <span>Last Modified</span>
                    {renderSortArrow("updatedAt")}
                </div>
                <div
                    className="col-span-5 sm:col-span-2 md:col-span-2 flex cursor-pointer items-center justify-end text-right transition-colors hover:text-foreground"
                    onClick={() => onSortChange("size")}
                >
                    <span>File Size</span>
                    {renderSortArrow("size")}
                </div>
                <div className="col-span-2 sm:col-span-1 flex items-center justify-end" />
            </div>

            {/* Virtualized Rows Container */}
            <div ref={parentRef} className="w-full flex-1 overflow-auto">
                <div
                    style={{
                        height: `${rowVirtualizer.getTotalSize()}px`,
                        width: "100%",
                        position: "relative",
                    }}
                >
                    {rowVirtualizer.getVirtualItems().map((virtualRow) => {
                        const item = items[virtualRow.index]
                        const isSelected = selectedIds.has(item.id)
                        const selectedItems = items.filter(i => selectedIds.has(i.id))
                        const menuItems = isSelected ? selectedItems : [item]

                        return (
                            <ItemContextMenu key={item.id} item={item} selectedItems={menuItems} onOperation={onOperation}>
                                <div
                                    data-selection-id={item.id}
                                    data-index={virtualRow.index}
                                    ref={rowVirtualizer.measureElement}
                                    style={{
                                        position: "absolute",
                                        top: 0,
                                        left: 0,
                                        width: "100%",
                                        transform: `translateY(${virtualRow.start}px)`,
                                    }}
                                    className={cn(
                                        "group grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm transition-colors cursor-pointer select-none",
                                        isSelected
                                            ? "bg-primary/10 text-foreground"
                                            : "bg-transparent hover:bg-muted/50 text-foreground/90"
                                    )}
                                    onClick={(e) => onItemClick(item, e)}
                                    onDoubleClick={() => onItemDoubleClick(item)}
                                    onContextMenu={(e) => onItemContextMenu(item, e)}
                                >
                                    {/* Name Column */}
                                    <div className="col-span-5 flex items-center gap-2.5 truncate">
                                        <ItemIcon type={item.type} name={item.name} mimeType={item.mimeType} color={item.color} thumbnail={item.thumbnail} />
                                        <span className="truncate"><ItemName name={item.name} type={item.type} /></span>
                                        {isKept(item.id) && <KeptMark />}
                                        <ConfidentialityBadge tag={item.confidentiality} />
                                    </div>

                                    {/* Owner Column */}
                                    <div className="col-span-2 hidden truncate text-xs text-muted-foreground sm:block">
                                        {item.owner || "me"}
                                    </div>

                                    {/* Last Modified Column */}
                                    <div className="col-span-2 hidden truncate text-xs text-muted-foreground md:block">
                                        <ProcessingText item={item}>{formatDate(item.updatedAt)}</ProcessingText>
                                    </div>

                                    {/* Size Column */}
                                    <div className="col-span-5 sm:col-span-2 md:col-span-2 text-right text-xs text-muted-foreground font-mono">
                                        {/* Where there is no room for the date */}
                                        {item.processing && <ProcessingText item={item} className="md:hidden" />}
                                        <span className={cn(item.processing && "hidden md:inline")}>
                                            {item.size ? formatBytes(item.size) : "--"}
                                        </span>
                                    </div>

                                    {/* Item Options Dropdown Button */}
                                    <div className="col-span-2 sm:col-span-1 flex items-center justify-end">
                                        <Button
                                            variant="ghost"
                                            size="icon"
                                            className="size-7 opacity-0 group-hover:opacity-100 transition-opacity"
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
                                            <MoreVertical className="size-4 text-muted-foreground" />
                                        </Button>
                                    </div>
                                </div>
                            </ItemContextMenu>
                        )
                    })}
                </div>
                {next && <NextPage key={next.cursor} load={next.load} />}
            </div>
        </div>
    )
}

