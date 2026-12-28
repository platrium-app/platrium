import edition from "@edition"
import {
  ArrowDownToLineIcon,
  ArrowRightLeftIcon,
  BanIcon,
  BoxesIcon,
  CloudIcon,
  HardDriveIcon,
  InfoIcon,
  KeyRound,
  MoreHorizontal,
  Pencil,
  PlayIcon,
  Trash2,
  ListChecks,
  WebhookIcon,
} from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Progress } from "@/components/ui/progress"
import { cn } from "@/lib/utils"
import { formatBytes } from "@/lib/format"
import { BackendStateBadge } from "./BackendStateBadge"
import {
  currentStep,
  inSetup,
  isMoving,
  isRemoving,
  moveStage,
  nameOf,
  placeOf,
  type BackendNode,
} from "./types"

export type BackendAction =
  | "setup"
  | "info"
  | "rename"
  | "keys"
  | "webhook"
  | "disable"
  | "enable"
  | "move"
  | "pool"
  | "remove"

function RowMenu({
  backend,
  canMove,
  hasPools,
  hasKeys,
  onAction,
}: {
  backend: BackendNode
  canMove: boolean
  hasPools: boolean
  hasKeys: boolean
  onAction: (action: BackendAction, backend: BackendNode) => void
}) {
  const item = (
    action: BackendAction,
    Icon: typeof BanIcon,
    label: string,
    destructive?: boolean
  ) => (
    <DropdownMenuItem
      variant={destructive ? "destructive" : "default"}
      onClick={() => onAction(action, backend)}
    >
      <Icon />
      {label}
    </DropdownMenuItem>
  )
  const setUp = !inSetup(backend) && !isRemoving(backend)
  const moves = isMoving(backend)
  const off = backend.state === "DISABLED" || backend.state === "MIGRATING"
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label={`Actions for ${nameOf(backend)}`}
          />
        }
      >
        <MoreHorizontal className="size-4 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-52">
        {inSetup(backend) && item("setup", ListChecks, "Setup progress")}
        {isRemoving(backend) && item("remove", ListChecks, "Removal progress")}
        {item("info", InfoIcon, "More info")}
        {item("rename", Pencil, "Rename")}
        {hasKeys &&
          // Keys that stopped working are a likely reason for the latter.
          (setUp || backend.state === "DEPROVISIONING_FAILED") &&
          item("keys", KeyRound, "Change keys")}
        {setUp &&
          backend.webhook &&
          item("webhook", WebhookIcon, "Webhook token")}
        {setUp &&
          moves &&
          item("move", ArrowRightLeftIcon, "Migration progress")}
        {setUp &&
          !moves &&
          canMove &&
          item("move", ArrowRightLeftIcon, "Migrate files")}
        {hasPools &&
          edition.ChangePoolDialog &&
          (inSetup(backend) || (backend.state === "DISABLED" && !moves)) &&
          item("pool", BoxesIcon, "Change pool")}
        {backend.state === "DISABLED" &&
          !moves &&
          item("enable", PlayIcon, "Enable")}
        {setUp && !off && !moves && item("disable", BanIcon, "Disable")}
        {(inSetup(backend) || (backend.state === "DISABLED" && !moves)) && (
          <>
            <DropdownMenuSeparator />
            {item("remove", Trash2, "Remove", true)}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** What there is to say about the state, in one line. */
function detail(b: BackendNode): string | null | undefined {
  if (b.state === "UNREACHABLE") return b.problem
  if (b.move && isMoving(b)) {
    const { state, problem, size } = b.move
    if (problem && state === "RUNNING") return problem
    return `${moveStage(b.move)}, ${formatBytes(Number(size))} migrated`
  }
  if (b.move && b.state === "DISABLED")
    return b.move.unreadable.length > 0
      ? "Migrated, except for unreadable contents"
      : "All files migrated"
  if (!inSetup(b) && !isRemoving(b)) return null
  const step = currentStep(b)
  if (!step) return null
  if (step.state === "FAILED") return step.message
  const steps = isRemoving(b) ? b.teardown : b.steps
  return `Step ${steps.indexOf(step) + 1} of ${steps.length}: ${step.title}`
}

/** A disk or bucket in its pool. */
export function BackendTile({
  backend: b,
  takesFiles,
  canMove,
  hasPools,
  hasKeys,
  onAction,
}: {
  backend: BackendNode
  /** Whether to say that new files go here. */
  takesFiles: boolean
  canMove: boolean
  hasPools: boolean
  hasKeys: boolean
  onAction: (action: BackendAction, backend: BackendNode) => void
}) {
  const about = detail(b)
  const place = b.name ? placeOf(b) : undefined
  const Icon = b.type === "attachedfs" ? HardDriveIcon : CloudIcon
  return (
    <li className="flex min-h-32 flex-col rounded-3xl bg-card p-4 shadow-sm ring-1 ring-foreground/5 dark:ring-foreground/10">
      <div className="flex items-start gap-3">
        <span
          className={cn(
            "flex size-9 shrink-0 items-center justify-center rounded-2xl bg-muted",
            b.state === "DISABLED" && "text-muted-foreground"
          )}
        >
          <Icon className="size-4.5" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-medium" title={nameOf(b)}>
            {nameOf(b)}
          </div>
          <div className="truncate text-xs text-muted-foreground" title={place}>
            {place ? `${b.typeTitle}, ${place}` : b.typeTitle}
          </div>
        </div>
        <div className="-mt-1 -mr-1.5">
          <RowMenu
            backend={b}
            canMove={canMove}
            hasPools={hasPools}
            hasKeys={hasKeys}
            onAction={onAction}
          />
        </div>
      </div>
      <div className="mt-auto flex flex-col gap-2 pt-4">
        {about && (
          <p
            className="line-clamp-2 text-xs text-muted-foreground first-letter:uppercase"
            title={about}
          >
            {about}
          </p>
        )}
        {b.move && isMoving(b) && (
          <Progress
            value={Math.floor(b.move.progress * 100)}
            aria-label={`Migration of ${nameOf(b)}`}
            className="**:data-[slot=progress-track]:h-1.5"
          />
        )}
        <div className="flex min-h-5 items-center justify-between gap-2 text-xs">
          <BackendStateBadge backend={b} />
          {takesFiles && (
            <span className="flex items-center gap-1 text-muted-foreground">
              <ArrowDownToLineIcon className="size-3.5" />
              Takes new files
            </span>
          )}
        </div>
      </div>
    </li>
  )
}
