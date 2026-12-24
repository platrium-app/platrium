import { useMutation } from "@apollo/client/react"
import { Check, Palette } from "lucide-react"
import { graphql } from "@/graphql"
import type { ItemColor } from "@/graphql/graphql"
import {
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
} from "@/components/ui/context-menu"
import { COLOR_SHADES, ITEM_COLORS } from "@/lib/colors"
import { cn } from "@/lib/utils"
import type { DriveItemNode } from "./FolderViewTypes"

const SET_FOLDER_COLOR = graphql(`
  mutation SetFolderColor($id: ID!, $color: ItemColor) {
    setFolderColor(id: $id, color: $color) {
      id
      color
    }
  }
`)

/** Gives folders a color, the same for everyone who sees them. */
export function FolderColorMenu({ folders }: { folders: DriveItemNode[] }) {
  // What it returns updates every list that shows the folder.
  const [setColor] = useMutation(SET_FOLDER_COLOR)
  const current = folders.every((f) => f.color === folders[0].color) ? (folders[0].color ?? null) : undefined
  const choose = (color: ItemColor | null) => {
    folders.forEach((f) => void setColor({ variables: { id: f.id, color } }).catch(() => {}))
  }

  return (
    <ContextMenuSub>
      <ContextMenuSubTrigger className="gap-2.5">
        <Palette className="size-4 text-muted-foreground" />
        <span>Folder color</span>
      </ContextMenuSubTrigger>
      <ContextMenuSubContent className="w-40">
        {ITEM_COLORS.map((color) => (
          <ContextMenuItem key={color} onClick={() => choose(color)}>
            <span className={cn("size-3.5 rounded-full", COLOR_SHADES[color].dot)} />
            <span>{COLOR_SHADES[color].label}</span>
            {current === color && <Check className="ml-auto size-4" />}
          </ContextMenuItem>
        ))}
        <ContextMenuSeparator />
        <ContextMenuItem onClick={() => choose(null)}>
          <span className="size-3.5 rounded-full border" />
          <span>None</span>
          {current === null && <Check className="ml-auto size-4" />}
        </ContextMenuItem>
      </ContextMenuSubContent>
    </ContextMenuSub>
  )
}
