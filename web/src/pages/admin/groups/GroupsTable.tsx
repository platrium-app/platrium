import { MoreHorizontal, Pencil, Trash2, Users } from "lucide-react"
import { NextPage, type Next } from "@/components/custom/NextPage"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { SourceBadge } from "@/pages/admin/users/SourceBadge"
import { cn } from "@/lib/utils"
import type { AdminGroupNode } from "./groupQueries"

// 12 columns; the menu always takes the last (see UsersTable).
const COL = {
  group: "col-span-8 sm:col-span-5",
  people: "col-span-3 sm:col-span-2",
  source: "hidden sm:col-span-4 sm:block md:col-span-2",
  created: "hidden md:col-span-2 md:block",
  menu: "col-span-1 col-start-12",
}

export type GroupAction = "members" | "rename" | "delete"

/** The organization's groups. A click on one shows who is in it. */
export function GroupsTable({
  groups,
  next,
  onAction,
}: {
  groups: AdminGroupNode[]
  next?: Next
  onAction: (action: GroupAction, group: AdminGroupNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.group}>Group</div>
        <div className={COL.people}>People</div>
        <div className={COL.source}>Source</div>
        <div className={COL.created}>Created</div>
        <div className={COL.menu} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {groups.map((group) => (
          <div
            key={group.id}
            className="group relative grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm text-foreground/90 transition-colors hover:bg-muted/50"
          >
            <div className={cn("flex min-w-0 items-center gap-3", COL.group)}>
              <Users className="size-4 shrink-0 text-muted-foreground" />
              {/* Covers the row, so that all of it can be clicked. */}
              <button
                type="button"
                className="min-w-0 truncate rounded-sm font-medium outline-none after:absolute after:inset-0 focus-visible:underline"
                onClick={() => onAction("members", group)}
              >
                {group.name}
              </button>
            </div>
            <div className={cn("tabular-nums", COL.people)}>
              {group.userCount}
            </div>
            <div className={cn("min-w-0", COL.source)}>
              <SourceBadge source={group.source} />
            </div>
            <div
              className={cn(
                "truncate text-xs text-muted-foreground",
                COL.created
              )}
            >
              {new Date(group.createdAt as string).toLocaleDateString(
                undefined,
                { dateStyle: "medium" }
              )}
            </div>
            <div className={cn("relative flex justify-end", COL.menu)}>
              {group.editable && <RowMenu group={group} onAction={onAction} />}
            </div>
          </div>
        ))}
        {next && <NextPage key={next.cursor} load={next.load} />}
      </div>
    </div>
  )
}

function RowMenu({
  group,
  onAction,
}: {
  group: AdminGroupNode
  onAction: (action: GroupAction, group: AdminGroupNode) => void
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            className="size-7 opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 data-[popup-open]:opacity-100"
            aria-label={`Actions for ${group.name}`}
          />
        }
      >
        <MoreHorizontal className="size-4 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-40">
        <DropdownMenuItem onClick={() => onAction("members", group)}>
          <Users />
          Members
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => onAction("rename", group)}>
          <Pencil />
          Rename
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          onClick={() => onAction("delete", group)}
        >
          <Trash2 />
          Delete
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
