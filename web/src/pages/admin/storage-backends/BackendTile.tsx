import edition from "@edition"
import {
  ArrowRightLeftIcon,
  BanIcon,
  BoxesIcon,
  CircleCheckIcon,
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
import { formatBytes, formatDate } from "@/lib/format"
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
        {backend.state === "FULL" &&
          item("enable", CircleCheckIcon, "Mark as not full")}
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
  if (b.state === "FULL") return "No room for new files"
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

/** The colors of the strip, which are those of the badge. */
function tint(b: BackendNode) {
  switch (b.state) {
    case "CONNECTED":
      return "bg-emerald-500/10 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-400"
    case "FULL":
      return "bg-amber-500/15 text-amber-700 dark:text-amber-400"
    case "UNREACHABLE":
    case "PROVISIONING_FAILED":
    case "DEPROVISIONING_FAILED":
      return "bg-destructive/10 text-destructive dark:bg-destructive/20"
    default:
      return "bg-muted text-muted-foreground"
  }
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
  const about = detail(b) ?? (takesFiles ? "Takes new files" : null)
  const Icon = b.type === "attachedfs" ? HardDriveIcon : CloudIcon
  return (
    <li className="flex min-h-24 shrink-0 overflow-hidden rounded-sm bg-card ring-1 ring-foreground/10">
      <div
        className={cn(
          "flex w-14 shrink-0 items-center justify-center",
          tint(b)
        )}
      >
        <Icon className="size-5" />
      </div>
      <div className="flex min-w-0 flex-1 flex-col justify-center py-3 pr-2 pl-4">
        <div className="flex items-center gap-2">
          <span
            className="min-w-0 flex-1 truncate text-sm font-medium"
            title={placeOf(b) ?? nameOf(b)}
          >
            {nameOf(b)}
          </span>
          <RowMenu
            backend={b}
            canMove={canMove}
            hasPools={hasPools}
            hasKeys={hasKeys}
            onAction={onAction}
          />
        </div>
        <p className="truncate pr-2 text-xs text-muted-foreground">
          {b.typeTitle}, added {formatDate(b.createdAt)}
        </p>
        <div className="mt-2 flex items-center gap-2 pr-2 text-xs">
          <BackendStateBadge backend={b} />
          {about && (
            <span
              className="min-w-0 truncate text-muted-foreground first-letter:uppercase"
              title={about}
            >
              {about}
            </span>
          )}
        </div>
        {b.move && isMoving(b) && (
          <Progress
            value={Math.floor(b.move.progress * 100)}
            aria-label={`Migration of ${nameOf(b)}`}
            className="mt-2 pr-2 **:data-[slot=progress-track]:h-1"
          />
        )}
      </div>
    </li>
  )
}
