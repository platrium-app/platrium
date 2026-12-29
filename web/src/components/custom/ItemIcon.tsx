import { File, FileArchive, FileCode, FileImage, FileText, Folder } from "lucide-react"
import * as React from "react"
import type { ItemColor } from "@/graphql/graphql"
import { COLOR_SHADES, PLAIN_FOLDER } from "@/lib/colors"
import { cn } from "@/lib/utils"

/**
 * The icon of a file or folder in a list, or the thumbnail in its place. A folder's has the color
 * that was chosen for it.
 */
export function ItemIcon({
  type,
  mimeType,
  color,
  thumbnail,
  className = "size-5",
  thumbnailClassName,
}: {
  type: string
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
  const shared = cn("shrink-0", className)
  if (type === "FOLDER") return <Folder className={cn(shared, color ? COLOR_SHADES[color].icon : PLAIN_FOLDER)} />
  if (mimeType?.startsWith("image/")) return <FileImage className={cn(shared, "text-purple-500")} />
  if (mimeType?.includes("json") || mimeType?.includes("javascript") || mimeType?.includes("go"))
    return <FileCode className={cn(shared, "text-amber-500")} />
  if (mimeType?.includes("zip") || mimeType?.includes("tar")) return <FileArchive className={cn(shared, "text-amber-600")} />
  if (mimeType?.includes("text") || mimeType?.includes("pdf")) return <FileText className={cn(shared, "text-blue-600")} />
  return <File className={cn(shared, "text-muted-foreground")} />
}
