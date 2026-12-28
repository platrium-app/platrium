import { useState } from "react"
import { Check, Copy, Smartphone } from "lucide-react"
import { ClientList } from "@/components/clients/ClientList"
import { useClients } from "@/components/clients/useClients"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"

const EXPIRY_OPTIONS = [
  { label: "30 days", days: 30 },
  { label: "90 days", days: 90 },
  { label: "1 year", days: 365 },
  { label: "No expiry (until unused)", days: 0 },
]

/** Devices and apps signed in as the current user, with revoke and manual app tokens. */
export default function DevicesAppsView() {
  useSetBreadcrumbs([{ label: "Devices & Apps", icon: Smartphone }])

  const list = useClients()
  const [creating, setCreating] = useState(false)
  const [newName, setNewName] = useState("")
  const [newDays, setNewDays] = useState(90)
  const [created, setCreated] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  const create = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    const res = await fetch("/api/auth/clients", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name: newName, expires_in_days: newDays || undefined }),
    })
    setBusy(false)
    if (!res.ok) {
      setError("Could not create the token.")
      return
    }
    setError("")
    setCreated((await res.json()).token)
    setNewName("")
    void list.reload()
  }

  const closeCreate = () => {
    setCreating(false)
    setCreated(null)
    setCopied(false)
  }

  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col gap-8 overflow-auto p-2">
      <ClientList {...list} onCreate={() => setCreating(true)} />

      <Dialog open={creating} onOpenChange={(o) => !o && closeCreate()}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{created ? "Copy your token" : "Create an app token"}</DialogTitle>
          </DialogHeader>
          {created ? (
            <div className="flex flex-col gap-3">
              <p className="text-sm text-muted-foreground">
                This is the only time it will be shown. Store it somewhere safe.
              </p>
              <div className="flex items-center gap-2">
                <code className="min-w-0 flex-1 break-all rounded bg-muted p-2 text-xs">{created}</code>
                <Button
                  variant="outline"
                  size="icon"
                  aria-label="Copy token"
                  onClick={async () => {
                    await navigator.clipboard.writeText(created)
                    setCopied(true)
                  }}
                >
                  {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
                </Button>
              </div>
              <DialogFooter>
                <Button onClick={closeCreate}>Done</Button>
              </DialogFooter>
            </div>
          ) : (
            <form onSubmit={create} className="flex flex-col gap-3">
              <Input
                placeholder="Name, e.g. CI pipeline"
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                required
                autoFocus
              />
              <select
                className="h-9 rounded-md border bg-background px-3 text-sm"
                value={newDays}
                onChange={(e) => setNewDays(Number(e.target.value))}
              >
                {EXPIRY_OPTIONS.map((o) => (
                  <option key={o.days} value={o.days}>Expires: {o.label}</option>
                ))}
              </select>
              {error && <p className="text-sm text-destructive">{error}</p>}
              <DialogFooter>
                <Button type="button" variant="ghost" onClick={closeCreate}>Cancel</Button>
                <Button type="submit" disabled={busy || !newName.trim()}>
                  {busy ? <Spinner /> : "Create"}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </div>
  )
}
