import type * as React from "react"
import type { ItemColor } from "@/graphql/graphql"
import { COLOR_SHADES } from "@/lib/colors"
import { cn } from "@/lib/utils"

/** How wide a tile is at least, and the space between two. */
export const TILE_WIDTH = 160
export const TILE_GAP = 12

/** For the icon in the middle of a tile: it is centered in what the name leaves free. */
export const TILE_ICON = "mb-11 size-12 stroke-[1.5]"

/**
 * Something in a grid: its icon on a tint of its color, or a picture that fills the tile, with
 * the name on a frosted strip over the bottom.
 */
export function Tile({
  color,
  title,
  note,
  mark,
  badge,
  selected,
  className,
  children,
  ...props
}: Omit<React.ComponentProps<"div">, "color" | "title"> & {
  color: ItemColor
  title: React.ReactNode
  note?: React.ReactNode
  /** At the end of the strip. */
  mark?: React.ReactNode
  /** In the upper left corner. */
  badge?: React.ReactNode
  selected?: boolean
}) {
  return (
    <div
      className={cn(
        "group/tile relative aspect-7/5 w-full cursor-pointer rounded-2xl text-left select-none",
        selected && "bg-primary/25 ring-2 ring-primary ring-inset",
        className
      )}
      {...props}
    >
      <div
        className={cn(
          "absolute isolate flex items-center justify-center overflow-hidden bg-background transition-[inset] duration-150 motion-reduce:transition-none",
          // The frame takes its room from the tile, so that the edge of a list can't cut it off.
          // Not with padding, which makes the tile higher in WebKit.
          selected ? "inset-1.5 rounded-[0.7rem]" : "inset-0 rounded-2xl"
        )}
      >
        <div
          className={cn("absolute inset-0 -z-10", COLOR_SHADES[color].tile)}
        />
        {children}
        {badge && (
          <div className="absolute top-2 left-2 flex max-w-[calc(100%-3.25rem)] rounded-full bg-background/80 backdrop-blur-md">
            {badge}
          </div>
        )}
        <div className="absolute inset-x-0 bottom-0 flex h-11 items-center gap-2 bg-background/80 px-3 backdrop-blur-md">
          <div className="min-w-0 flex-1">
            <p className="truncate text-xs font-medium text-foreground">
              {title}
            </p>
            {note && (
              <p className="truncate text-[11px] text-muted-foreground">
                {note}
              </p>
            )}
          </div>
          {mark}
        </div>
        {/* Over everything, so that a picture doesn't hide it. */}
        <div className="pointer-events-none absolute inset-0 rounded-[inherit] ring-1 ring-foreground/10 transition-colors ring-inset group-hover/tile:bg-foreground/5" />
      </div>
    </div>
  )
}
