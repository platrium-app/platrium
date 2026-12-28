import { useEffect, useState } from "react"
import { Button, Spinner } from "web"
import { restoreLists } from "./lists"
import { accounts, choose, setTitle } from "./native"
import { SignIn } from "./SignIn"
import { usePolled } from "./usePolled"
import { Window } from "./Window"

const CHOSEN = "account"

/** Everything on the page belongs to one account, so another one gets a new page. */
function show(key: string) {
  localStorage.setItem(CHOSEN, key)
  window.location.replace("/home")
}

export function App() {
  // `platrium login` changes them too.
  const { answer: all, error, refresh } = usePolled(accounts)
  const [adding, setAdding] = useState(false)
  const [ready, setReady] = useState<string | null>(null)
  const [warning, setWarning] = useState<string | null>(null)
  const [problem, setProblem] = useState("")

  const chosen = localStorage.getItem(CHOSEN)
  const account = all?.find((a) => a.key === chosen) ?? all?.[0]
  const key = account?.key

  useEffect(() => {
    if (!key || key === ready) return
    // The account that was shown is gone.
    if (ready) return show(key)
    localStorage.setItem(CHOSEN, key)
    choose(key)
      .then(restoreLists)
      .then(
        () => setReady(key),
        (e) => setProblem(String(e))
      )
  }, [key, ready])

  const isSignedOut = !!all && !account
  useEffect(() => {
    if (isSignedOut) void setTitle("Platrium")
  }, [isSignedOut])

  if (error || problem) return <Message text={error || problem} />
  if (warning) return <Message text={`You are signed out here, but ${warning}`} onDone={() => setWarning(null)} />
  if (!all) return null
  if (!account || adding) return <SignIn onDone={show} onBack={account && (() => setAdding(false))} />
  if (key !== ready) return <Message />
  return (
    <Window
      all={all}
      account={account}
      onChoose={show}
      onAdd={() => setAdding(true)}
      onSignedOut={(warning) => {
        setWarning(warning)
        return refresh()
      }}
    />
  )
}

function Message({ text, onDone }: { text?: string; onDone?: () => void }) {
  return (
    <main className="flex h-screen flex-col items-center justify-center gap-4 p-6 text-center">
      {text ? <p className="max-w-md text-sm break-words">{text}</p> : <Spinner className="size-6 text-muted-foreground" />}
      {onDone && <Button onClick={onDone}>OK</Button>}
    </main>
  )
}
