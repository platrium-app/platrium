import { BookUser, FolderRoot, Pencil } from "lucide-react"
import { limitText } from "@/components/storage/limit"
import { StorageBar } from "@/components/storage/StorageBar"
import { readStorage } from "@/components/storage/storage"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"
import { driveTitle, type AdminDriveNode } from "./storageQueries"

// 12 columns; the button always takes the last (see UsersTable).
const COL = {
  drive: "col-span-5 md:col-span-4",
  usage: "col-span-6 sm:col-span-4 md:col-span-5",
  limit: "hidden sm:col-span-2 sm:block",
  edit: "col-span-1 col-start-12",
}

/** Drives, what they hold and what they may. */
export function DrivesTable({
  drives,
  onEdit,
}: {
  drives: AdminDriveNode[]
  onEdit: (drive: AdminDriveNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.drive}>Drive</div>
        <div className={COL.usage}>Usage</div>
        <div className={COL.limit}>Limit</div>
        <div className={COL.edit} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {drives.map((drive) => {
          const { limit } = readStorage(drive.metadata)
          const Icon = drive.owner ? FolderRoot : BookUser
          return (
            <div
              key={drive.id}
              className="group grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm text-foreground/90 transition-colors hover:bg-muted/50"
            >
              <div className={cn("flex min-w-0 items-center gap-3", COL.drive)}>
                <Icon className="hidden size-4 shrink-0 text-muted-foreground sm:block" />
                <div className="min-w-0">
                  <div className="truncate font-medium">{driveTitle(drive)}</div>
                  <div className="truncate text-xs text-muted-foreground">
                    {drive.owner?.email ?? "Shared drive"}
                  </div>
                </div>
              </div>
              <div className={cn("min-w-0 text-xs text-muted-foreground", COL.usage)}>
                <StorageBar storage={drive.metadata} />
              </div>
              <div className={COL.limit}>
                <div className="flex flex-wrap items-center gap-1.5">
                  {limitText(limit)}
                  {drive.limitKind !== "DEFAULT" && <Badge variant="secondary">Custom</Badge>}
                </div>
              </div>
              <div className={cn("flex items-center justify-end", COL.edit)}>
                <Button
                  variant="ghost"
                  size="icon"
                  className="size-7"
                  aria-label={`Change the limit of ${driveTitle(drive)}`}
                  onClick={() => onEdit(drive)}
                >
                  <Pencil className="size-4 text-muted-foreground" />
                </Button>
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
