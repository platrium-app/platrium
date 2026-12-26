import { InfoIcon } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { formatDateTime } from "@/lib/format"
import { backendName } from "./format"
import type { QueueNode } from "./types"

const COL = {
  queue: "col-span-6 min-w-0 md:col-span-4",
  backend: "col-span-4 min-w-0 md:col-span-2",
  group: "hidden min-w-0 md:col-span-2 md:block",
  owner: "hidden min-w-0 md:col-span-2 md:block",
  actions: "col-span-2 flex justify-end md:col-span-2",
}

/** Every queue: where it is kept, which job group handles it, and whose it is. */
export function QueuesTable({
  queues,
  onMoreInfo,
}: {
  queues: QueueNode[]
  onMoreInfo: (queue: QueueNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.queue}>Queues</div>
        <div className={COL.backend}>Backend</div>
        <div className={COL.group}>Job Group</div>
        <div className={COL.owner}>Belongs to</div>
        <div className={COL.actions} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {queues.map((queue) => {
          const since = `Registered ${formatDateTime(queue.createdAt)}`
          return (
            <div
              key={queue.id}
              className="grid grid-cols-12 items-center gap-2 border-b px-4 py-2 text-sm text-foreground/90"
            >
              <div className={COL.queue}>
                <div
                  className="truncate font-mono font-medium"
                  title={queue.name}
                >
                  {queue.name}
                </div>
                <div
                  className="truncate text-xs text-muted-foreground"
                  title={since}
                >
                  {since}
                </div>
              </div>
              <div className={COL.backend}>
                <Badge variant="secondary" className="max-w-full">
                  <span className="truncate">{backendName(queue.backend)}</span>
                </Badge>
              </div>
              <div className={COL.group}>
                {queue.jobGroup ? (
                  <div className="truncate font-mono" title={queue.jobGroup}>
                    {queue.jobGroup}
                  </div>
                ) : (
                  <span className="text-muted-foreground">None</span>
                )}
              </div>
              <div className={COL.owner}>
                <div>{queue.ownerKind}</div>
                <div
                  className="truncate font-mono text-xs text-muted-foreground"
                  title={queue.ownerId}
                >
                  {queue.ownerId}
                </div>
              </div>
              <div className={COL.actions}>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => onMoreInfo(queue)}
                  aria-label={`More info about ${queue.name}`}
                >
                  <InfoIcon className="md:hidden" />
                  <span className="hidden md:inline">More info</span>
                </Button>
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
