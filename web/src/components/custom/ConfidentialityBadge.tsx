import { Badge } from "@/components/ui/badge"
import type { ItemColor } from "@/graphql/graphql"
import { COLOR_SHADES } from "@/lib/colors"
import { cn } from "@/lib/utils"

export interface Tag {
  id: string
  name: string
  description: string
  color: ItemColor
}

/** How confidential something is. Shows nothing without a tag. */
export function ConfidentialityBadge({ tag, className }: { tag?: Tag | null; className?: string }) {
  if (!tag) return null
  return (
    <Badge
      title={tag.description || `Confidentiality: ${tag.name}`}
      className={cn("max-w-40", COLOR_SHADES[tag.color].badge, className)}
    >
      <span className="truncate">{tag.name}</span>
    </Badge>
  )
}
