import { useState } from "react"
import { Bell, Laptop, Plus, Smartphone, Terminal, Trash2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { useServer } from "@/universal/server"
import type { ClientInfo, useClients } from "./useClients"

function formatWhen(iso: string) {
  return new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })
}

function ClientIcon({ client }: { client: ClientInfo }) {
  if (client.kind === "APP") return <Terminal className="size-5" />
  return client.platform === "MACOS" ? <Laptop className="size-5" /> : <Smartphone className="size-5" />
}

/** Has a notification sent to the device, to see whether they arrive there. */
function TestPushButton({ client }: { client: ClientInfo }) {
  const [state, setState] = useState<"idle" | "sending" | "sent" | "failed">("idle")
  const server = useServer()
  const send = async () => {
    setState("sending")
    const res = await server.request(`/api/auth/clients/${encodeURIComponent(client.id)}/test_push`, { method: "POST" })
      .catch(() => null)
    setState(res?.ok ? "sent" : "failed")
  }
  return (
    <Button
      variant="ghost"
      size="sm"
      aria-label={`Send a test notification to ${client.name}`}
      title="Send a test notification"
      onClick={send}
      disabled={state === "sending"}
    >
      {state === "sending" ? <Spinner /> : <Bell className="size-4" />}
      <span aria-live="polite">{state === "sent" ? "Sent" : state === "failed" ? "Failed" : ""}</span>
    </Button>
  )
}

function ClientRow({ client, onRevoke }: { client: ClientInfo; onRevoke: (c: ClientInfo) => void }) {
  const details = [client.platform, client.app_version && `v${client.app_version}`]
    .filter(Boolean)
    .join(" · ")
  return (
    <li className="flex items-center gap-3 rounded-md border p-3">
      <ClientIcon client={client} />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <span className="truncate font-medium">{client.name}</span>
          {client.current && (
            <span className="rounded bg-primary/10 px-1.5 py-0.5 text-xs text-primary">This session</span>
          )}
        </div>
        <div className="text-xs text-muted-foreground">
          {details && <>{details} · </>}Last used {formatWhen(client.last_used_at)}
          {client.expires_at && <> · Expires {formatWhen(client.expires_at)}</>}
        </div>
      </div>
      {client.push && <TestPushButton client={client} />}
      <Button variant="ghost" size="icon" aria-label={`Revoke ${client.name}`} onClick={() => onRevoke(client)}>
        <Trash2 className="size-4" />
      </Button>
    </li>
  )
}

/** Devices and apps, which can be signed out here. */
export function ClientList({
  clients,
  error,
  reload,
  onCreate,
}: ReturnType<typeof useClients> & {
  /** Somebody wants a new token. */
  onCreate: () => void
}) {
  const server = useServer()
  const [revoking, setRevoking] = useState<ClientInfo | null>(null)
  const [revokeError, setRevokeError] = useState("")
  const [busy, setBusy] = useState(false)

  const revoke = async () => {
    if (!revoking) return
    setBusy(true)
    const res = await server
      .request(`/api/auth/clients/${encodeURIComponent(revoking.id)}`, { method: "DELETE" })
      .catch(() => null)
    setBusy(false)
    if (res?.ok || res?.status === 404) {
      setRevoking(null)
      setRevokeError("")
      void reload()
    } else {
      setRevokeError("Could not revoke. Please try again.")
    }
  }

  const shownError = error || revokeError
  const devices = clients?.filter((c) => c.kind === "DEVICE") ?? []
  const apps = clients?.filter((c) => c.kind === "APP") ?? []

  return (
    <>
      {shownError && <div className="rounded-md bg-destructive/15 p-3 text-sm text-destructive">{shownError}</div>}
      {!clients && !shownError && <Spinner className="mx-auto size-6 text-muted-foreground" />}

      {clients && (
        <>
          <section className="flex flex-col gap-3">
            <h2 className="text-lg font-semibold">Devices</h2>
            <p className="text-sm text-muted-foreground">
              Phones and computers where you are signed in to a Platrium app.
            </p>
            {devices.length === 0 ? (
              <p className="text-sm text-muted-foreground">No devices yet.</p>
            ) : (
              <ul className="flex flex-col gap-2">
                {devices.map((c) => <ClientRow key={c.id} client={c} onRevoke={setRevoking} />)}
              </ul>
            )}
          </section>

          <section className="flex flex-col gap-3">
            <div className="flex items-center justify-between">
              <h2 className="text-lg font-semibold">Apps</h2>
              <Button size="sm" onClick={onCreate}>
                <Plus className="size-4" /> Create token
              </Button>
            </div>
            <p className="text-sm text-muted-foreground">
              Command-line tools, drive mounts and scripts that access Platrium as you.
            </p>
            {apps.length === 0 ? (
              <p className="text-sm text-muted-foreground">No apps yet.</p>
            ) : (
              <ul className="flex flex-col gap-2">
                {apps.map((c) => <ClientRow key={c.id} client={c} onRevoke={setRevoking} />)}
              </ul>
            )}
          </section>
        </>
      )}

      <Dialog open={!!revoking} onOpenChange={(o) => !o && setRevoking(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Revoke “{revoking?.name}”?</DialogTitle>
          </DialogHeader>
          <p className="text-sm text-muted-foreground">
            It will be signed out immediately and will need your approval to connect again.
          </p>
          <DialogFooter>
            <Button variant="ghost" onClick={() => setRevoking(null)} disabled={busy}>Cancel</Button>
            <Button variant="destructive" onClick={revoke} disabled={busy}>
              {busy ? <Spinner /> : "Revoke"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
