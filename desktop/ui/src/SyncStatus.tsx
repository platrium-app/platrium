import { useEffect, useRef, useState } from "react"
import { CircleAlert, CircleCheck, CloudOff, FolderOpen, HardDriveDownload, LogIn, RefreshCw, type LucideIcon } from "lucide-react"
import { Button, ItemName, Spinner } from "web"
import { openFolder, startAgent, type AccountStatus, type Agent } from "./native"

interface Message {
  icon: LucideIcon | typeof Spinner
  title: string
  text?: string
  tone?: "good" | "bad"
}

const count = (number: number, what: string) => `${number} ${what}${number === 1 ? "" : "s"}`

function messageOf({ problem, waiting, unsent, missing, missing_because }: AccountStatus): Message {
  if (problem === "signed-out") {
    return { icon: LogIn, title: "Signed out", text: "Sign in again to see new files and send your changes.", tone: "bad" }
  }
  if (problem === "unreachable") {
    const text = waiting > 0 ? `${count(waiting, "change")} will be sent when it is back.` : "Files you opened before still work."
    return { icon: CloudOff, title: "The server can't be reached", text }
  }
  if (unsent.some((change) => change.problem)) {
    return { icon: CircleAlert, title: "Some changes were refused", text: "They are only on this computer.", tone: "bad" }
  }
  if (waiting > 0) return { icon: RefreshCw, title: `Sending ${count(waiting, "change")}` }
  if (missing_because) {
    return { icon: CircleAlert, title: `${count(missing, "file")} can't be kept offline yet`, text: missing_because, tone: "bad" }
  }
  if (missing > 0) return { icon: HardDriveDownload, title: `Downloading ${count(missing, "file")} to keep offline` }
  return { icon: CircleCheck, title: "All files are up to date", tone: "good" }
}

const COLOR = { good: "text-green-600 dark:text-green-500", bad: "text-destructive" }

/** One line below the pages: what the agent is doing for the account. */
export function SyncStatus({
  agent,
  status,
  refresh,
  onSignIn,
  onError,
}: {
  /** Nothing until it was asked. */
  agent?: Agent
  status?: AccountStatus
  refresh: () => Promise<void>
  onSignIn: () => void
  onError: (error: unknown) => void
}) {
  const [problem, setProblem] = useState("")
  const [starting, setStarting] = useState(true)
  const [isOpen, setOpen] = useState(false)
  const started = useRef(false)

  const start = async () => {
    setStarting(true)
    setProblem("")
    await startAgent().catch((e) => setProblem(String(e)))
    await refresh()
    setStarting(false)
  }

  const isMissing = agent?.exists && !agent.status
  useEffect(() => {
    // Once by itself, and then only if the user wants it.
    if (!isMissing || started.current) return
    started.current = true
    void start()
  })

  // Not on this system yet.
  if (!agent?.exists) return null

  const hasStopped = isMissing && !starting
  const { icon: Icon, title, text, tone }: Message = status
    ? messageOf(status)
    : hasStopped
      ? { icon: CircleAlert, title: "Your files are not shown on this computer", text: problem || "The program for that has stopped.", tone: "bad" }
      : { icon: Spinner, title: "Getting your files ready" }
  const unsent = status?.unsent ?? []

  return (
    <footer className="shrink-0 border-t text-sm">
      {isOpen && unsent.length > 0 && (
        <ul className="max-h-48 overflow-y-auto border-b px-4 py-2">
          {unsent.map(({ path, problem }) => {
            const at = path.lastIndexOf("/")
            return (
              <li key={path} className="flex items-baseline gap-3 py-1" title={path}>
                <span className="truncate">
                  <ItemName name={path.slice(at + 1)} />
                </span>
                <span className={`truncate text-xs ${problem ? "text-destructive" : "text-muted-foreground"}`}>
                  {problem ?? path.slice(0, Math.max(at, 0))}
                </span>
              </li>
            )
          })}
          {status!.waiting > unsent.length && <li className="py-1 text-muted-foreground">and {status!.waiting - unsent.length} more</li>}
        </ul>
      )}
      <div className="flex h-10 items-center gap-2 px-4">
        <Icon className={`size-4 shrink-0 ${tone ? COLOR[tone] : "text-muted-foreground"}`} />
        <p className="min-w-0 flex-1 truncate" aria-live="polite">
          {title}
          {text && <span className="ml-2 text-muted-foreground">{text}</span>}
        </p>
        {unsent.length > 0 && (
          <Button variant="ghost" size="sm" aria-expanded={isOpen} onClick={() => setOpen(!isOpen)}>
            {isOpen ? "Hide" : "Details"}
          </Button>
        )}
        {hasStopped && (
          <Button size="sm" onClick={() => void start()}>
            Try again
          </Button>
        )}
        {status?.problem === "signed-out" && (
          <Button size="sm" onClick={onSignIn}>
            Sign in
          </Button>
        )}
        {status && (
          <Button variant="ghost" size="sm" onClick={() => openFolder().catch(onError)}>
            <FolderOpen />
            Open folder
          </Button>
        )}
      </div>
    </footer>
  )
}
