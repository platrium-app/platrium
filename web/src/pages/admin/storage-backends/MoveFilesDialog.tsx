import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { FileWarningIcon } from "lucide-react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Progress, ProgressLabel } from "@/components/ui/progress"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { formatBytes, formatDateTime } from "@/lib/format"
import { cn } from "@/lib/utils"
import {
  MOVE_STORAGE_BACKEND_FILES,
  PAUSE_STORAGE_MOVE,
  RESUME_STORAGE_MOVE,
  STOP_STORAGE_MOVE,
} from "./backendQueries"
import {
  isMoving,
  moveStage,
  moveTargets,
  nameOf,
  type BackendNode,
} from "./types"

type Move = NonNullable<BackendNode["move"]>

/** Asks where the files of a storage backend go, and then shows how far that is. */
export function MoveFilesDialog({
  backend,
  backends,
  onClose,
}: {
  backend: BackendNode
  backends: BackendNode[]
  onClose: () => void
}) {
  const refetch = {
    refetchQueries: ["StorageBackends"],
    awaitRefetchQueries: true,
  }
  const [start, starting] = useMutation(MOVE_STORAGE_BACKEND_FILES, refetch)
  const [pause, pausing] = useMutation(PAUSE_STORAGE_MOVE, refetch)
  const [resume, resuming] = useMutation(RESUME_STORAGE_MOVE, refetch)
  const [stop, stopping] = useMutation(STOP_STORAGE_MOVE, refetch)
  const busy = [starting, pausing, resuming, stopping].some((m) => m.loading)
  const [error, setError] = useState<string | null>(null)
  const [again, setAgain] = useState(false)

  const targets = moveTargets(backend, backends)
  const [chosen, setChosen] = useState("")
  const to = targets.some((b) => b.id === chosen) ? chosen : targets[0]?.id
  const name = nameOf(backend)
  const nameOfId = (id: string) => {
    const other = backends.find((b) => b.id === id)
    return other ? nameOf(other) : id
  }

  const move = again && !isMoving(backend) ? null : backend.move
  const run = async (action: () => Promise<unknown>) => {
    setError(null)
    try {
      await action()
      setAgain(false)
    } catch (err) {
      setError(errorMessage(err))
    }
  }
  const variables = { id: backend.id }

  let title = `Migrate the files of ${name}`
  let description =
    "All files stay available during the migration. New files go to other storage."
  if (move?.state === "DONE") {
    title = "Migration complete"
    description = `All files are now in ${nameOfId(move.to)}.`
    if (move.unreadable.length > 0)
      description = `All readable files are now in ${nameOfId(move.to)}.`
  } else if (move) {
    title = `Migrating to ${nameOfId(move.to)}`
    description =
      move.state === "PAUSED"
        ? "The migration is paused. All files stay available."
        : "The migration continues if you close this window."
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <div className={dialogLayout.body}>
          {move ? (
            <MoveProgress move={move} />
          ) : (
            <>
              <div className="flex flex-col gap-2">
                <Label htmlFor="move-to">Destination</Label>
                <Select
                  value={to}
                  onValueChange={(v) => v && setChosen(v)}
                  items={Object.fromEntries(
                    targets.map((b) => [b.id, nameOf(b)])
                  )}
                  disabled={busy}
                >
                  <SelectTrigger id="move-to" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {targets.map((b) => (
                        <SelectItem key={b.id} value={b.id}>
                          {nameOf(b)}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </div>
              <p className="text-sm text-muted-foreground">
                The data passes through this server. Cloud providers may charge
                for outgoing traffic.
              </p>
            </>
          )}
        </div>
        {error && <p className={dialogLayout.error}>{error}</p>}
        <DialogFooter className={dialogLayout.footer}>
          {!move ? (
            <>
              <Button variant="outline" onClick={onClose} disabled={busy}>
                Cancel
              </Button>
              <Button
                onClick={() =>
                  run(() => start({ variables: { ...variables, to: to! } }))
                }
                disabled={busy || !to}
              >
                {busy && <Spinner />}
                Migrate
              </Button>
            </>
          ) : move.state === "DONE" ? (
            <>
              {targets.length > 0 && move.unreadable.length > 0 && (
                <Button variant="outline" onClick={() => setAgain(true)}>
                  Try again
                </Button>
              )}
              <Button onClick={onClose}>Close</Button>
            </>
          ) : move.state === "STOPPING" ? (
            <Button variant="outline" onClick={onClose}>
              Close
            </Button>
          ) : (
            <>
              <Button
                variant="outline"
                onClick={() => run(() => stop({ variables }))}
                disabled={busy}
              >
                Stop
              </Button>
              {move.problem && move.state === "RUNNING" && (
                <Button
                  variant="outline"
                  onClick={() => run(() => resume({ variables }))}
                  disabled={busy}
                >
                  Try again
                </Button>
              )}
              <Button
                onClick={() =>
                  run(() =>
                    (move.state === "PAUSED" ? resume : pause)({ variables })
                  )
                }
                disabled={busy}
              >
                {busy && <Spinner />}
                {move.state === "PAUSED" ? "Resume" : "Pause"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** How far a move is, and what keeps it from going on. */
export function MoveProgress({ move }: { move: Move }) {
  return (
    <>
      {move.state !== "DONE" && (
        <Progress value={Math.floor(move.progress * 100)}>
          <ProgressLabel>
            {formatBytes(Number(move.size))} migrated
          </ProgressLabel>
          <span className="ml-auto text-sm text-muted-foreground tabular-nums">
            {stage(move)}
          </span>
        </Progress>
      )}
      {move.waitsUntil && (
        <section className="flex flex-col gap-2 text-sm">
          <h3 className="font-medium">Why it isn't complete yet</h3>
          <ul className="flex list-disc flex-col gap-1 pl-5 text-muted-foreground">
            <li>
              All readable files are migrated, and their old copies deleted.
            </li>
            <li>
              Upload links to a bucket work for 12 hours and can't be revoked,
              so earlier uploads may still arrive in the old storage.
            </li>
            <li>Late uploads are migrated automatically.</li>
            <li>
              The migration completes by {formatDateTime(move.waitsUntil)}.
            </li>
          </ul>
        </section>
      )}
      {move.problem && move.state === "RUNNING" && (
        <p className="text-sm break-words text-destructive">
          <span className="font-medium first-letter:uppercase">
            {move.problem}.
          </span>{" "}
          Next attempt: {formatDateTime(move.retryAt)}.
        </p>
      )}
      {move.unreadable.length > 0 && (
        <section className="flex flex-col gap-2 text-sm">
          <h3 className="font-medium">Unreadable contents</h3>
          <p className="text-muted-foreground">
            Missing or damaged. This storage can't be removed while files use
            them.
          </p>
          <ul className="max-h-48 overflow-y-auto rounded-md border bg-muted/20 p-2">
            {move.unreadable.map((id) => (
              <li key={id} className="flex items-center gap-2 px-2 py-1.5">
                <FileWarningIcon className="size-4 shrink-0 text-muted-foreground" />
                <span className="truncate font-mono text-xs" title={id}>
                  {id}
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  )
}

function stage(move: Move): string {
  if (move.state === "PAUSED") return "Paused"
  if (move.state === "STOPPING") return "Stopping"
  return moveStage(move)
}
