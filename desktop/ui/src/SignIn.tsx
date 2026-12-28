import { useState, type FormEvent } from "react"
import { ArrowLeft } from "lucide-react"
import { Button, Input, Label, PlatriumLogo, Spinner } from "web"
import { cancelSignIn, checkServer, signIn } from "./native"

type Step = "address" | "not-encrypted" | "browser"

/** Signing in happens in the browser, so there is only the server to ask for. */
export function SignIn({ onDone, onBack }: { onDone: (key: string) => void; onBack?: () => void }) {
  const [typed, setTyped] = useState("")
  const [step, setStep] = useState<Step>("address")
  const [error, setError] = useState("")

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError("")
    try {
      const { server, is_open_to_others } = await checkServer(typed)
      if (is_open_to_others && step !== "not-encrypted") {
        setStep("not-encrypted")
        return
      }
      setStep("browser")
      const account = await signIn(server)
      if (account) onDone(account.key)
    } catch (e) {
      setError(String(e))
      setStep("address")
    }
  }

  const cancel = () => {
    void cancelSignIn()
    setStep("address")
  }

  return (
    <main className="flex h-screen flex-col">
      <div className="flex h-12 shrink-0 items-center px-4">
        {onBack && step !== "browser" && (
          <Button variant="ghost" size="icon-sm" aria-label="Back" onClick={onBack}>
            <ArrowLeft />
          </Button>
        )}
      </div>
      <div className="mx-auto flex w-full max-w-sm flex-1 flex-col justify-center gap-6 px-6 pb-16">
        <div className="flex flex-col items-center gap-3 text-center">
          <PlatriumLogo className="size-14" />
          <h1 className="text-xl font-semibold tracking-tight">
            {step === "browser" ? "Continue in your browser" : "Sign in to Platrium"}
          </h1>
          {step === "browser" && (
            <p className="text-sm text-muted-foreground">Sign in on the page that has just opened, and allow this computer.</p>
          )}
        </div>
        {step === "browser" ? (
          <div className="flex flex-col items-center gap-6">
            <Spinner className="size-6 text-muted-foreground" />
            <Button variant="outline" onClick={cancel}>
              Cancel
            </Button>
          </div>
        ) : (
          <form onSubmit={submit} className="flex flex-col gap-3">
            <Label htmlFor="server">Your organization's address</Label>
            <Input
              id="server"
              value={typed}
              onChange={(e) => {
                setTyped(e.target.value)
                setStep("address")
              }}
              placeholder="files.example.org"
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
              autoFocus
              required
            />
            {step === "not-encrypted" && (
              <p className="rounded-2xl bg-amber-500/10 p-3 text-sm">
                The connection to this address isn't encrypted. Others on the network could read your files.
              </p>
            )}
            {error && <p className="text-sm text-destructive">{error}</p>}
            <Button type="submit" variant={step === "not-encrypted" ? "warning" : "default"}>
              {step === "not-encrypted" ? "Sign in anyway" : "Sign in"}
            </Button>
          </form>
        )}
      </div>
    </main>
  )
}
