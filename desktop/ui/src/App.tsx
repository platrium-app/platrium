import { useState } from "react"
import { Button } from "web"
import { AccountMenu } from "./AccountMenu"
import { Files } from "./Files"
import { accounts, agent } from "./native"
import { SignIn } from "./SignIn"
import { usePolled } from "./usePolled"

export function App() {
  // `platrium login` changes them too.
  const { answer: all, error, refresh } = usePolled(accounts)
  const running = usePolled(agent)
  const [chosen, setChosen] = useState(() => localStorage.getItem("account"))
  const [adding, setAdding] = useState(false)
  const [warning, setWarning] = useState<string | null>(null)

  const choose = (key: string) => {
    localStorage.setItem("account", key)
    setChosen(key)
  }

  if (error) return <p className="p-6 text-sm text-destructive">{error}</p>
  if (warning) {
    return (
      <main className="flex h-screen flex-col items-center justify-center gap-4 p-6 text-center">
        <p className="text-sm break-words">You are signed out here, but {warning}</p>
        <Button onClick={() => setWarning(null)}>OK</Button>
      </main>
    )
  }
  if (!all) return null

  const account = all.find((a) => a.key === chosen) ?? all[0]
  if (!account || adding) {
    return (
      <SignIn
        onDone={async (key) => {
          await refresh()
          choose(key)
          setAdding(false)
        }}
        onBack={account && (() => setAdding(false))}
      />
    )
  }
  return (
    <div className="flex h-screen flex-col">
      <AccountMenu
        key={`menu ${account.key}`}
        all={all}
        account={account}
        status={running.answer?.status?.accounts.find((a) => a.key === account.key)}
        onChoose={choose}
        onAdd={() => setAdding(true)}
        onSignedOut={(warning) => {
          setWarning(warning)
          return refresh()
        }}
      />
      <Files key={account.key} account={account} agent={running.answer} refresh={running.refresh} onSignIn={() => setAdding(true)} />
    </div>
  )
}
