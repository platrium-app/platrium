import { useState } from "react"
import { useSearchParams } from "react-router-dom"
import { useMutation, useQuery } from "@apollo/client/react"
import edition from "@edition"
import { CircleAlertIcon, Plus, Server, ShieldCheck } from "lucide-react"
import { InfoList, InfoPopover } from "@/components/custom/InfoPopover"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ChangeKeysModal } from "@/components/modals/ChangeKeysModal"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { BackendInfoDialog } from "./BackendInfoDialog"
import {
  CHANGE_STORAGE_BACKEND_KEYS,
  RENAME_STORAGE_BACKEND,
  SET_STORAGE_BACKEND_ENABLED,
  STORAGE_BACKEND_TYPES,
} from "./backendQueries"
import type { BackendAction } from "./BackendRow"
import { MoveFilesDialog } from "./MoveFilesDialog"
import { PoolCard } from "./PoolCard"
import { RemoveBackendDialog } from "./RemoveBackendDialog"
import { SetupWizard } from "./SetupWizard"
import { nameOf, type BackendNode } from "./types"
import { WebhookDialog } from "./Webhook"
import { useStorageBackends } from "./useStorageBackends"

type OpenDialog = {
  kind: Exclude<BackendAction, "enable">
  /** Missing while one is being added. */
  id?: string
  /** Where that one goes at first. */
  pool?: string
}

const FACTS = [
  "Files are kept in storage backends, such as a disk or a bucket. Each one is in a storage pool.",
  "New files go to the oldest connected storage in the pool. If it is down, they go to the next one there, and never to another pool.",
  "You can migrate files from one storage backend to another in the same pool.",
  "The last connected storage of a pool in use can't be disabled. The default pool always counts as in use.",
]

/** Where the bytes of files are kept, for administrators of the native tenant. */
export default function AdminStorageBackendsView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Storage", icon: Server },
  ])

  const { data, loading, error } = useStorageBackends()
  const { data: typeData } = useQuery(STORAGE_BACKEND_TYPES)
  const refetch = {
    refetchQueries: ["StorageBackends"],
    awaitRefetchQueries: true,
  }
  const [rename] = useMutation(RENAME_STORAGE_BACKEND, refetch)
  const [setEnabled] = useMutation(SET_STORAGE_BACKEND_ENABLED, refetch)
  const [changeKeys] = useMutation(CHANGE_STORAGE_BACKEND_KEYS, refetch)
  // The setup of a new server ends with ?add if it has no storage yet.
  const [params, setParams] = useSearchParams()
  const [dialog, setDialog] = useState<OpenDialog | null>(() =>
    params.has("add") ? { kind: "setup" } : null
  )
  const [actionError, setActionError] = useState<string | null>(null)

  const backends = data?.storageBackends ?? []
  const pools = data?.storagePools ?? []
  const setUp = (pool?: string) => setDialog({ kind: "setup", pool })
  const types = typeData?.storageBackendTypes ?? []
  const typeOf = (b?: BackendNode) => types.find((t) => t.id === b?.type)
  const keysOf = (b?: BackendNode) =>
    typeOf(b)?.fields.filter((f) => f.isKey) ?? []
  const chosen = backends.find((b) => b.id === dialog?.id)
  const id = chosen?.id ?? ""
  const name = chosen ? nameOf(chosen) : ""
  const close = () => {
    setDialog(null)
    if (params.has("add")) setParams({}, { replace: true })
  }
  const isOpen = (kind: BackendAction) =>
    dialog?.kind === kind && chosen !== undefined

  const handleAction = async (action: BackendAction, backend: BackendNode) => {
    setActionError(null)
    if (action !== "enable") return setDialog({ kind: action, id: backend.id })
    try {
      await setEnabled({ variables: { id: backend.id, enabled: true } })
    } catch (err) {
      setActionError(errorMessage(err))
    }
  }

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <div className="flex shrink-0 flex-wrap items-center gap-2 pb-3">
        <div className="flex items-center gap-1.5">
          <p className="text-sm text-muted-foreground">
            The disks and buckets that hold all files on this server.
          </p>
          <InfoPopover title="How storage works">
            <InfoList facts={[...FACTS, ...(edition.poolFacts ?? [])]} />
          </InfoPopover>
        </div>
        <div className="ml-auto flex flex-wrap items-center justify-end gap-2">
          {edition.StorageActions && <edition.StorageActions />}
          {types.length > 0 && (
            <Button onClick={() => setUp()}>
              <Plus className="size-4" />
              <span>Add Storage Backend</span>
            </Button>
          )}
        </div>
      </div>

      {actionError && (
        <p className="shrink-0 pb-2 text-sm font-medium text-destructive">
          {actionError}
        </p>
      )}

      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the storage backends"
          description={error.message}
        />
      ) : (
        <div className="-mx-1 min-h-0 flex-1 overflow-auto px-1 pt-1 pb-4">
          <div
            className={cn(
              "grid gap-4",
              pools.length > 1 && "xl:grid-cols-2"
            )}
          >
            {pools.map((pool) => (
              <PoolCard
                key={pool.id}
                pool={pool}
                pools={pools}
                backends={backends.filter((b) => b.pool === pool.id)}
                hasKeys={(b) => keysOf(b).length > 0}
                onAdd={types.length > 0 ? () => setUp(pool.id) : undefined}
                onAction={handleAction}
              />
            ))}
          </div>
        </div>
      )}

      {dialog?.kind === "setup" && (
        <SetupWizard
          types={types}
          pools={pools}
          pool={dialog.pool}
          backend={chosen}
          onAdded={(added) => setDialog({ kind: "setup", id: added })}
          onClose={close}
        />
      )}
      {isOpen("info") && (
        <BackendInfoDialog
          backend={chosen!}
          type={typeOf(chosen)}
          onClose={close}
        />
      )}
      <NamePromptModal
        isOpen={isOpen("rename")}
        onClose={close}
        title="Rename storage"
        initialValue={chosen?.name}
        allowEmpty
        onSubmit={async (next) => {
          await rename({ variables: { id, name: next } })
        }}
      />
      <ConfirmModal
        isOpen={isOpen("disable")}
        onClose={close}
        title={`Disable ${name}?`}
        description="It gets no new files. The files in it still open."
        confirmLabel="Disable"
        onConfirm={() => setEnabled({ variables: { id, enabled: false } })}
      />
      {isOpen("keys") && (
        <ChangeKeysModal
          of={name}
          description="They are tried before they replace the old ones. If it has a queue, that keeps its keys, which you change on the Queues page."
          fields={keysOf(chosen)}
          onSave={(keys) => changeKeys({ variables: { id, keys } })}
          onClose={close}
        />
      )}
      {isOpen("webhook") && <WebhookDialog backend={chosen!} onClose={close} />}
      {isOpen("move") && (
        <MoveFilesDialog
          backend={chosen!}
          backends={backends}
          onClose={close}
        />
      )}
      {isOpen("pool") && edition.ChangePoolDialog && (
        <edition.ChangePoolDialog
          backend={{ ...chosen!, name }}
          pools={pools}
          onClose={close}
        />
      )}
      {dialog?.kind === "remove" && (
        <RemoveBackendDialog backend={chosen} onClose={close} />
      )}
    </div>
  )
}
