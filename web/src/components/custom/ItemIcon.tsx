import { Folder } from "lucide-react"
import * as React from "react"
import type { ItemColor } from "@/graphql/graphql"
import { COLOR_SHADES, PLAIN_FOLDER } from "@/lib/colors"
import { fileKind } from "@/lib/fileKinds"
import { cn } from "@/lib/utils"

/**
 * The icon of a file or folder, or the thumbnail in its place. A folder's has the color that
 * was chosen for it.
 */
export function ItemIcon({
  type = "FILE",
  name,
  mimeType,
  color,
  thumbnail,
  className = "size-5",
  thumbnailClassName,
}: {
  type?: string
  name?: string
  mimeType?: string | null
  color?: ItemColor | null
  thumbnail?: string | null
  className?: string
  /** For the thumbnail, instead of className. */
  thumbnailClassName?: string
}) {
  const [broken, setBroken] = React.useState<string>()
  if (thumbnail && thumbnail !== broken)
    return (
      <img
        src={thumbnail}
        alt=""
        loading="lazy"
        decoding="async"
        draggable={false}
        onError={() => setBroken(thumbnail)}
        className={cn(
          "shrink-0 rounded-sm object-cover",
          mimeType === "application/pdf" && "object-top", // where its title is
          thumbnailClassName ?? className
        )}
      />
    )
  const kind =
    type === "FOLDER"
      ? { icon: Folder, color: color ?? PLAIN_FOLDER }
      : fileKind(name, mimeType)
  return (
    <kind.icon
      className={cn("shrink-0", COLOR_SHADES[kind.color].icon, className)}
    />
  )
}
