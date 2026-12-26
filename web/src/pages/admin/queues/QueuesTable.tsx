import { InfoIcon, KeyRound, MoreHorizontal } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { formatDateTime } from "@/lib/format"
import { backendName } from "./format"
import { QueueStateBadge } from "./QueueStateBadge"
import type { Problem, QueueNode } from "./types"

const COL = {
  queue: "col-span-7 min-w-0 md:col-span-4",
  state: "col-span-4 min-w-0 md:col-span-2",
  backend: "hidden min-w-0 md:col-span-2 md:block",
  group: "hidden min-w-0 md:col-span-3 md:block",
  actions: "col-span-1 col-start-12 flex justify-end",
}

/** Every queue: whether it can be reached, where it is kept, and which job group handles it. */
export function QueuesTable({
  queues,
  problemOf,
  onMoreInfo,
  onChangeKeys,
}: {
  queues: QueueNode[]
  problemOf: (queue: QueueNode) => Problem
  onMoreInfo: (queue: QueueNode) => void
  /** Undefined for somebody who may not do it. */
  onChangeKeys?: (queue: QueueNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.queue}>Queues</div>
        <div className={COL.state}>Status</div>
        <div className={COL.backend}>Backend</div>
        <div className={COL.group}>Job Group</div>
        <div className={COL.actions} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {queues.map((queue) => {
          const problem = problemOf(queue)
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
              <div className={COL.state}>
                <QueueStateBadge problem={problem} />
                {problem && (
                  <div
                    className="mt-1 truncate text-xs text-muted-foreground first-letter:uppercase"
                    title={problem}
                  >
                    {problem}
                  </div>
                )}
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
              <div className={COL.actions}>
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <Button
                        variant="ghost"
                        size="icon"
                        className="size-7"
                        aria-label={`Actions for ${queue.name}`}
                      />
                    }
                  >
                    <MoreHorizontal className="size-4 text-muted-foreground" />
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="min-w-44">
                    <DropdownMenuItem onClick={() => onMoreInfo(queue)}>
                      <InfoIcon />
                      More info
                    </DropdownMenuItem>
                    {onChangeKeys && queue.keyFields.length > 0 && (
                      <DropdownMenuItem onClick={() => onChangeKeys(queue)}>
                        <KeyRound />
                        Change keys
                      </DropdownMenuItem>
                    )}
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
