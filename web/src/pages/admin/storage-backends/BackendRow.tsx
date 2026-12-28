import edition from "@edition"
import {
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

/** A storage backend in the card of its pool. */
export function BackendRow({
  backend: b,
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
  const about = detail(b)
  const Icon = b.type === "attachedfs" ? HardDriveIcon : CloudIcon
  return (
    <li className="flex items-center gap-3 py-2.5">
      <Icon className="size-4 shrink-0 text-muted-foreground" />
      <div className="min-w-0 flex-1">
        <div
          className={cn(
            "truncate text-sm font-medium",
            !b.name && "font-mono",
            b.state === "DISABLED" && "text-muted-foreground"
          )}
          title={nameOf(b)}
        >
          {nameOf(b)}
        </div>
        <div
          className="truncate text-xs text-muted-foreground"
          title={about ?? undefined}
        >
          {b.typeTitle}
          {about && ` · ${about}`}
        </div>
      </div>
      <BackendStateBadge backend={b} />
      <RowMenu
        backend={b}
        canMove={canMove}
        hasPools={hasPools}
        hasKeys={hasKeys}
        onAction={onAction}
      />
    </li>
  )
}
