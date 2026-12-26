import {
  BanIcon,
  InfoIcon,
  MoreHorizontal,
  Pencil,
  PlayIcon,
  Trash2,
  Upload,
  Wrench,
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
import { cn } from "@/lib/utils"
import { BackendStateBadge } from "./BackendStateBadge"
import { currentStep, inSetup, type BackendNode } from "./types"

// 12 columns; the menu always takes the last (see UsersTable).
const COL = {
  name: "col-span-6 min-w-0 md:col-span-4",
  state: "col-span-5 min-w-0 md:col-span-5",
  files: "hidden md:col-span-2 md:block",
  menu: "col-span-1 col-start-12 flex justify-end",
}

export type BackendAction =
  | "setup"
  | "info"
  | "rename"
  | "use"
  | "disable"
  | "enable"
  | "remove"

function RowMenu({
  backend,
  onAction,
}: {
  backend: BackendNode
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
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label={`Actions for ${backend.name}`}
          />
        }
      >
        <MoreHorizontal className="size-4 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-52">
        {inSetup(backend)
          ? item("setup", Wrench, "Show the setup")
          : item("info", InfoIcon, "More info")}
        {item("rename", Pencil, "Rename")}
        {backend.state === "CONNECTED" &&
          backend.canStoreFiles &&
          !backend.takesNewFiles &&
          item("use", Upload, "Use for new files")}
        {backend.state === "DISABLED" && item("enable", PlayIcon, "Enable")}
        {!inSetup(backend) &&
          backend.state !== "DISABLED" &&
          !backend.takesNewFiles &&
          item("disable", BanIcon, "Disable")}
        {!backend.takesNewFiles && (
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
  if (!inSetup(b)) return null
  const step = currentStep(b)
  if (!step) return null
  if (b.state === "PROVISIONING_FAILED") return step.message
  return `Step ${b.steps.indexOf(step) + 1} of ${b.steps.length}: ${step.title}`
}

export function BackendsTable({
  backends,
  onAction,
}: {
  backends: BackendNode[]
  onAction: (action: BackendAction, backend: BackendNode) => void
}) {
  return (
    <div className="flex min-h-0 w-full flex-1 flex-col overflow-hidden">
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.name}>Storage</div>
        <div className={COL.state}>Status</div>
        <div className={COL.files}>New files</div>
        <div className={COL.menu} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {backends.map((b) => (
          <div
            key={b.id}
            className={cn(
              "grid grid-cols-12 items-center gap-2 border-b px-4 py-3 text-sm text-foreground/90",
              b.state === "DISABLED" && "text-muted-foreground"
            )}
          >
            <div className={COL.name}>
              <button
                type="button"
                className="block max-w-full truncate rounded-sm text-left font-medium outline-none hover:underline focus-visible:ring-3 focus-visible:ring-ring/50"
                onClick={() => onAction(inSetup(b) ? "setup" : "info", b)}
              >
                {b.name}
              </button>
              <div className="truncate text-xs text-muted-foreground">
                {b.typeTitle}
              </div>
            </div>
            <div className={cn("flex flex-col items-start gap-1", COL.state)}>
              <BackendStateBadge backend={b} />
              {detail(b) && (
                <div
                  className="max-w-full truncate text-xs text-muted-foreground"
                  title={detail(b) ?? undefined}
                >
                  {detail(b)}
                </div>
              )}
            </div>
            <div className={COL.files}>
              {b.takesNewFiles && <Badge variant="outline">Go here</Badge>}
            </div>
            <div className={COL.menu}>
              <RowMenu backend={b} onAction={onAction} />
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
