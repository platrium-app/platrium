import edition from "@edition"
import {
  ArrowRightLeftIcon,
  BanIcon,
  BoxesIcon,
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
  moveTargets,
  nameOf,
  poolName,
  type BackendNode,
  type PoolNode,
} from "./types"

// 12 columns; the menu always takes the last (see UsersTable).
const COL = {
  name: "col-span-6 min-w-0 md:col-span-4",
  backend: "hidden min-w-0 md:col-span-3 md:block",
  state: "col-span-5 min-w-0 md:col-span-4",
  menu: "col-span-1 col-start-12 flex justify-end",
}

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

/** The storage backends, grouped by their pools if there are several. */
export function BackendsTable({
  backends,
  pools,
  hasKeys,
  onAction,
}: {
  backends: BackendNode[]
  pools: PoolNode[]
  hasKeys: (backend: BackendNode) => boolean
  onAction: (action: BackendAction, backend: BackendNode) => void
}) {
  const row = (b: BackendNode) => (
    <div
      key={b.id}
      className={cn(
        "grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm text-foreground/90",
        b.state === "DISABLED" && "text-muted-foreground"
      )}
    >
      <div className={COL.name}>
        <div
          className={cn("truncate font-medium", !b.name && "font-mono")}
          title={nameOf(b)}
        >
          {nameOf(b)}
        </div>
        <div className="truncate text-xs text-muted-foreground md:hidden">
          {b.typeTitle}
        </div>
      </div>
      <div className={cn("truncate", COL.backend)}>{b.typeTitle}</div>
      <div className={cn("flex flex-col items-start gap-1", COL.state)}>
        <BackendStateBadge backend={b} />
        {detail(b) && (
          <div
            className="max-w-full truncate text-xs text-muted-foreground first-letter:uppercase"
            title={detail(b) ?? undefined}
          >
            {detail(b)}
          </div>
        )}
      </div>
      <div className={COL.menu}>
        <RowMenu
          backend={b}
          canMove={moveTargets(b, backends).length > 0}
          hasPools={pools.length > 1}
          hasKeys={hasKeys(b)}
          onAction={onAction}
        />
      </div>
    </div>
  )
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.name}>Name</div>
        <div className={COL.backend}>Backend</div>
        <div className={COL.state}>Status</div>
        <div className={COL.menu} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {pools.length > 1
          ? pools.map((pool) => {
              const inPool = backends.filter((b) => b.pool === pool.id)
              return (
                <section key={pool.id} aria-label={poolName(pool)}>
                  <div className="flex min-h-12 items-center gap-2 border-b bg-muted/40 px-4 py-2">
                    <BoxesIcon className="size-4 shrink-0 text-muted-foreground" />
                    <h2 className="max-w-60 shrink-0 truncate text-sm font-medium">
                      {poolName(pool)}
                    </h2>
                    {edition.StoragePool && (
                      <edition.StoragePool
                        pool={pool}
                        isEmpty={inPool.length === 0}
                      />
                    )}
                  </div>
                  {inPool.map(row)}
                  {inPool.length === 0 && (
                    <p className="border-b px-4 py-4 text-sm text-muted-foreground">
                      No storage yet. Choose this pool when you add some.
                    </p>
                  )}
                </section>
              )
            })
          : backends.map(row)}
      </div>
    </div>
  )
}
