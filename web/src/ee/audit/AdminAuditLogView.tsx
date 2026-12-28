import { useState, type ReactNode } from "react"
import { useMutation, useQuery, useSubscription } from "@apollo/client/react"
import { CircleAlertIcon, ScrollText, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { isAsked } from "@/components/server-form/values"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { errorMessage } from "@/lib/errors"
import { formatAgo, formatDateTime } from "@/lib/format"
import {
  AUDIT_LOG,
  AUDIT_LOG_CHANGED,
  DELETE_AUDIT_DESTINATION,
  SET_AUDIT_LOG_ENABLED,
  TEST_AUDIT_LOG,
  type Destination,
  type DestinationType,
} from "./auditQueries"
import { DestinationDialog } from "./DestinationDialog"

/** Should the live connection be gone. */
const POLL_MS = 30_000

/** Where the audit log of the organization goes, and whether it gets there. */
export default function AdminAuditLogView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Audit Log", icon: ScrollText },
  ])
  const { data, error, refetch } = useQuery(AUDIT_LOG, {
    fetchPolicy: "cache-and-network",
    pollInterval: POLL_MS,
  })
  useSubscription(AUDIT_LOG_CHANGED, {
    ignoreResults: true,
    onData: () => void refetch(),
  })
  const [editing, setEditing] = useState(false)

  if (!data) {
    return error ? (
      <PlaceholderView
        icon={CircleAlertIcon}
        variant="error"
        title="Couldn't load the audit log"
        description={error.message}
      />
    ) : (
      <div className="flex flex-1 items-center justify-center">
        <Spinner className="size-6 text-muted-foreground" />
      </div>
    )
  }

  const { possible, types, destination } = data.auditLog
  const type = types.find((t) => t.id === destination?.type) ?? types[0]

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-auto">
      {destination ? (
        <Status
          destination={destination}
          type={type}
          possible={possible}
          onEdit={() => setEditing(true)}
        />
      ) : possible ? (
        <PlaceholderView
          icon={ScrollText}
          title="Audit log not configured"
          description="Send a record of sign-ins, file activity and administrator actions to your log management or SIEM. Platrium doesn't keep a copy."
          action={<Button onClick={() => setEditing(true)}>Set up</Button>}
        />
      ) : (
        <PlaceholderView
          icon={ScrollText}
          title="Audit logs aren't available on this server"
          description="Events wait in a queue that has to survive a crash. Whoever runs this server can set QUEUE_BACKEND to redis or sqs."
        />
      )}
      {editing && (
        <DestinationDialog
          type={type}
          destination={destination ?? undefined}
          onClose={() => setEditing(false)}
        />
      )}
    </div>
  )
}

function Status({
  destination: d,
  type,
  possible,
  onEdit,
}: {
  destination: Destination
  type: DestinationType
  possible: boolean
  onEdit: () => void
}) {
  const refetch = { refetchQueries: ["AuditLog"], awaitRefetchQueries: true }
  const [setEnabled, switching] = useMutation(SET_AUDIT_LOG_ENABLED, refetch)
  const [test, testing] = useMutation(TEST_AUDIT_LOG, refetch)
  const [remove] = useMutation(DELETE_AUDIT_DESTINATION, refetch)
  const [confirming, setConfirming] = useState<"off" | "delete" | null>(null)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(
    null
  )
  const busy = switching.loading || testing.loading
  const values = Object.fromEntries(d.settings.map((s) => [s.name, s.value]))

  const ask = (what: typeof confirming) => {
    setResult(null)
    setConfirming(what)
  }

  const run = async (action: () => Promise<unknown>, ok?: string) => {
    setResult(null)
    try {
      await action()
      if (ok) setResult({ ok: true, text: ok })
    } catch (err) {
      setResult({ ok: false, text: errorMessage(err) })
    }
  }

  return (
    <div className="flex max-w-3xl flex-col gap-4 px-1 pt-1 pb-4">
      <p className="text-sm text-muted-foreground">
        Platrium sends sign-ins, what people do with files and what
        administrators do to this destination, with IP addresses. It doesn't
        keep a copy.
      </p>

      {d.failingSince != null && (
        <Notice
          title={`Nothing gets through since ${formatDateTime(d.failingSince)}`}
        >
          {d.problem} Platrium keeps trying. Events that can't be sent for 3
          days are lost.
        </Notice>
      )}
      {d.dropped > 0 && (
        <Notice
          title={
            d.dropped === 1
              ? "1 event was lost"
              : `${d.dropped.toLocaleString()} events were lost`
          }
        >
          From {formatDateTime(d.droppedFrom)} to {formatDateTime(d.droppedTo)}.
        </Notice>
      )}
      {!possible && d.enabled && (
        <Notice title="Nothing is recorded">
          This server has no queue any more that survives a crash. Whoever runs
          it can set QUEUE_BACKEND to redis or sqs.
        </Notice>
      )}

      <dl className="divide-y rounded-2xl border text-sm">
        <Row label="Status">
          {!d.enabled ? (
            <Badge variant="outline">Off</Badge>
          ) : d.failingSince || !possible ? (
            <Badge variant="destructive">Failing</Badge>
          ) : (
            <Badge variant="success">On</Badge>
          )}
        </Row>
        <Row label="Type">{type.name}</Row>
        {type.fields
          .filter((f) => isAsked(f, values))
          .map((f) => (
            <Row key={f.name} label={f.label}>
              {f.kind === "SECRET"
                ? d.secretsSet.includes(f.name)
                  ? "Set"
                  : "Not set"
                : (f.choices.find((c) => c.value === values[f.name])?.label ??
                  values[f.name])}
            </Row>
          ))}
        <Row label="Last success">
          {d.lastSuccessAt ? (
            <span title={formatDateTime(d.lastSuccessAt)}>
              {formatAgo(d.lastSuccessAt)}
            </span>
          ) : (
            "Never"
          )}
        </Row>
      </dl>

      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" onClick={onEdit} disabled={busy || !possible}>
          Change
        </Button>
        <Button
          variant="outline"
          onClick={() => run(test, "The test event arrived.")}
          disabled={busy}
        >
          {testing.loading && <Spinner />}
          Send test event
        </Button>
        {d.enabled ? (
          <Button variant="outline" onClick={() => ask("off")} disabled={busy}>
            Turn off
          </Button>
        ) : (
          <>
            <Button
              onClick={() =>
                run(() => setEnabled({ variables: { enabled: true } }))
              }
              disabled={busy || !possible}
            >
              {switching.loading && <Spinner />}
              Turn on
            </Button>
            <Button
              variant="destructive"
              onClick={() => ask("delete")}
              disabled={busy}
            >
              Delete
            </Button>
          </>
        )}
      </div>
      {result && (
        <p
          role="status"
          className={
            result.ok
              ? "text-sm text-muted-foreground"
              : "text-sm font-medium text-destructive"
          }
        >
          {result.text}
        </p>
      )}

      <ConfirmModal
        isOpen={confirming === "off"}
        onClose={() => setConfirming(null)}
        onConfirm={() => setEnabled({ variables: { enabled: false } })}
        title="Turn off the audit log?"
        description="What happens while it is off isn't recorded anywhere, and can't be sent later."
        confirmLabel="Turn off"
        destructive
      />
      <ConfirmModal
        isOpen={confirming === "delete"}
        onClose={() => setConfirming(null)}
        onConfirm={() => remove()}
        title="Delete this destination?"
        description="Events that still wait to be sent are lost. What the destination has stays there."
        confirmLabel="Delete"
        destructive
      />
    </div>
  )
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-3 items-center gap-4 px-4 py-3">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="col-span-2 min-w-0 break-words">{children}</dd>
    </div>
  )
}

function Notice({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div
      role="alert"
      className="flex gap-3 rounded-2xl bg-destructive/10 px-4 py-3 text-sm"
    >
      <CircleAlertIcon className="mt-0.5 size-4 shrink-0 text-destructive" />
      <div className="min-w-0">
        <p className="font-medium text-destructive">{title}</p>
        <p className="break-words">{children}</p>
      </div>
    </div>
  )
}
