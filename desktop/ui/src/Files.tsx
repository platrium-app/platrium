import { useEffect, useRef, useState } from "react"
import { CircleAlert, CircleCheck, CloudOff, ExternalLink, FolderOpen, LogIn, RefreshCw, type LucideIcon } from "lucide-react"
import { Button, ItemName, Spinner } from "web"
import { openFolder, openWeb, startAgent, type Account, type AccountStatus, type Agent } from "./native"

interface Message {
  icon: LucideIcon
  title: string
  text?: string
  tone?: "good" | "bad"
}

function messageOf({ problem, waiting, unsent }: AccountStatus): Message {
  const changes = waiting === 1 ? "1 change" : `${waiting} changes`
  if (problem === "signed-out") {
    return { icon: LogIn, title: "Signed out", text: "Sign in again to see new files and send your changes.", tone: "bad" }
  }
  if (problem === "unreachable") {
    const kept = waiting > 0 ? `${changes} will be sent when it is back.` : "Files you opened before still work."
    return { icon: CloudOff, title: "The server can't be reached", text: kept }
  }
  const refused = unsent.some((change) => change.problem)
  if (refused) return { icon: CircleAlert, title: "Some changes were refused", text: "They are only on this computer.", tone: "bad" }
  if (waiting > 0) return { icon: RefreshCw, title: `Sending ${changes}` }
  return { icon: CircleCheck, title: "Everything is up to date", tone: "good" }
}

/** What the agent is doing for an account. */
export function Files({
  account,
  agent,
  refresh,
  onSignIn,
}: {
  account: Account
  /** Nothing until it was asked. */
  agent?: Agent
  refresh: () => Promise<void>
  onSignIn: () => void
}) {
  const [error, setError] = useState("")
  const [starting, setStarting] = useState(false)
  const started = useRef(false)

  const start = async () => {
    setStarting(true)
    setError("")
    await startAgent().catch((e) => setError(String(e)))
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

  const webApp = (
    <Button variant="outline" onClick={() => openWeb(account.key, "/").catch((e) => setError(String(e)))}>
      <ExternalLink />
      Open the web app
    </Button>
  )

  if (!agent) return null
  if (!agent.exists) {
    return (
      <Notice icon={FolderOpen} title="Files are not on this computer yet" text="They will come to this system later.">
        {webApp}
      </Notice>
    )
  }

  const status = agent.status?.accounts.find((a) => a.key === account.key)
  if (!status) {
    if (error || (isMissing && !starting)) {
      return (
        <Notice icon={CircleAlert} title="Your files are not shown" text={error || "The program that shows them has stopped."} tone="bad">
          <Button onClick={() => void start()}>Try again</Button>
        </Notice>
      )
    }
    return (
      <div className="grid flex-1 place-items-center">
        <Spinner className="size-6 text-muted-foreground" />
      </div>
    )
  }

  return (
    <>
      <Notice {...messageOf(status)}>
        {status.problem === "signed-out" ? (
          <Button onClick={onSignIn}>Sign in</Button>
        ) : (
          <Button onClick={() => openFolder(account.key).catch((e) => setError(String(e)))}>
            <FolderOpen />
            Open the folder
          </Button>
        )}
        {webApp}
        {error && <p className="text-sm text-destructive">{error}</p>}
      </Notice>
      {status.unsent.length > 0 && <Unsent {...status} />}
    </>
  )
}

function Notice({ icon: Icon, title, text, tone, children }: Message & { children: React.ReactNode }) {
  const color = { good: "text-green-600 dark:text-green-500", bad: "text-destructive" }
  return (
    <section className="flex flex-1 flex-col items-center justify-center gap-4 p-6 text-center" aria-live="polite">
      <Icon className={`size-12 ${tone ? color[tone] : "text-muted-foreground"}`} strokeWidth={1.5} />
      <div className="flex flex-col gap-1">
        <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
        {text && <p className="text-sm text-muted-foreground">{text}</p>}
      </div>
      <div className="flex flex-col gap-2">{children}</div>
    </section>
  )
}

function Unsent({ unsent, waiting }: AccountStatus) {
  return (
    <section className="flex max-h-1/2 flex-col border-t">
      <h3 className="px-4 pt-3 pb-1 text-xs font-medium text-muted-foreground">Not on the server yet</h3>
      <ul className="overflow-y-auto px-4 pb-3">
        {unsent.map(({ path, problem }) => {
          const at = path.lastIndexOf("/")
          return (
            <li key={path} className="py-1.5 text-sm" title={path}>
              <div className="truncate">
                <ItemName name={path.slice(at + 1)} />
              </div>
              <div className={`text-xs ${problem ? "text-destructive" : "truncate text-muted-foreground"}`}>
                {problem ?? path.slice(0, Math.max(at, 0))}
              </div>
            </li>
          )
        })}
        {waiting > unsent.length && <li className="py-1.5 text-sm text-muted-foreground">and {waiting - unsent.length} more</li>}
      </ul>
    </section>
  )
}
