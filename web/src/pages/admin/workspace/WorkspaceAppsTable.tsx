import {
  AppWindow,
  BanIcon,
  MoreHorizontal,
  Pencil,
  PlayIcon,
  RefreshCw,
  Trash2,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { formatAgo } from "@/lib/format"
import { cn } from "@/lib/utils"
import { PROTOCOLS } from "./protocols"
import type { WorkspaceAppNode } from "./workspaceQueries"

// 12 columns; the menu always takes the last, so it stays at the right edge at
// every width (see UsersTable).
const COL = {
  app: "col-span-8 sm:col-span-6 md:col-span-5",
  opens: "hidden sm:col-span-5 sm:block md:col-span-4",
  status: "hidden md:col-span-2 md:block",
  menu: "col-span-4 sm:col-span-1 sm:col-start-12",
}

export type AppAction = "edit" | "check" | "disable" | "enable" | "delete"

function RowMenu({
  app,
  onAction,
}: {
  app: WorkspaceAppNode
  onAction: (action: AppAction, app: WorkspaceAppNode) => void
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            className="size-7 opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 data-[popup-open]:opacity-100"
            aria-label={`Actions for ${app.name}`}
          />
        }
      >
        <MoreHorizontal className="size-4 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-48">
        <DropdownMenuItem onClick={() => onAction("edit", app)}>
          <Pencil />
          Edit
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => onAction("check", app)}>
          <RefreshCw />
          Check again
        </DropdownMenuItem>
        {app.enabled ? (
          <DropdownMenuItem onClick={() => onAction("disable", app)}>
            <BanIcon />
            Disable
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem onClick={() => onAction("enable", app)}>
            <PlayIcon />
            Enable
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          onClick={() => onAction("delete", app)}
        >
          <Trash2 />
          Delete
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function whatItOpens(app: WorkspaceAppNode) {
  const count = (types: WorkspaceAppNode["fileTypes"]) =>
    `${types.length} file ${types.length === 1 ? "type" : "types"}`
  const edits = app.fileTypes.filter((t) => t.canEdit)
  const views = app.fileTypes.filter((t) => !t.canEdit)
  return [
    edits.length > 0 && `Edits ${count(edits)}`,
    views.length > 0 && `Views ${count(views)}`,
  ]
    .filter(Boolean)
    .join(" · ")
}

/** The organization's WorkSpace apps. */
export function WorkspaceAppsTable({
  apps,
  onAction,
}: {
  apps: WorkspaceAppNode[]
  onAction: (action: AppAction, app: WorkspaceAppNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.app}>App</div>
        <div className={COL.opens}>Opens</div>
        <div className={COL.status}>Status</div>
        <div className={COL.menu} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {apps.map((app) => (
          <div
            key={app.id}
            className={cn(
              "group grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm text-foreground/90 transition-colors hover:bg-muted/50",
              !app.enabled && "text-muted-foreground"
            )}
          >
            <div className={cn("min-w-0", COL.app)}>
              <div className="truncate font-medium">{app.name}</div>
              <div className="truncate text-xs text-muted-foreground">
                {PROTOCOLS[app.protocol].label} · {app.url}
              </div>
            </div>
            <div
              className={cn("min-w-0 text-xs text-muted-foreground", COL.opens)}
              title={app.fileTypes.map((t) => t.extension).join(", ")}
            >
              <div className="truncate">{whatItOpens(app)}</div>
              <div className="truncate">
                Checked {formatAgo(app.fileTypesReadAt)}
              </div>
            </div>
            <div className={COL.status}>
              {app.enabled ? (
                <Badge variant="secondary">
                  <AppWindow />
                  Enabled
                </Badge>
              ) : (
                <Badge variant="destructive">Disabled</Badge>
              )}
            </div>
            <div className={cn("flex items-center justify-end", COL.menu)}>
              <RowMenu app={app} onAction={onAction} />
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
