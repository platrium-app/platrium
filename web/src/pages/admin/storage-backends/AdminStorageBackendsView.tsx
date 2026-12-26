import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { CircleAlertIcon, Plus, Server, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { errorMessage } from "@/lib/errors"
import { BackendInfoDialog } from "./BackendInfoDialog"
import {
  REMOVE_STORAGE_BACKEND,
  RENAME_STORAGE_BACKEND,
  SET_STORAGE_BACKEND_ENABLED,
  STORAGE_BACKEND_TYPES,
  USE_STORAGE_BACKEND_FOR_NEW_FILES,
} from "./backendQueries"
import { BackendsTable, type BackendAction } from "./BackendsTable"
import { SetupWizard } from "./SetupWizard"
import type { BackendNode } from "./types"
import { useStorageBackends } from "./useStorageBackends"

type OpenDialog = {
  kind: Exclude<BackendAction, "enable">
  /** Missing while one is being added. */
  id?: string
}

/** Where the bytes of files are kept, for administrators of the native tenant. */
export default function AdminStorageBackendsView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Storage Backends", icon: Server },
  ])

  const { data, loading, error } = useStorageBackends()
  const { data: typeData } = useQuery(STORAGE_BACKEND_TYPES)
  const refetch = {
    refetchQueries: ["StorageBackends"],
    awaitRefetchQueries: true,
  }
  const [rename] = useMutation(RENAME_STORAGE_BACKEND, refetch)
  const [setEnabled] = useMutation(SET_STORAGE_BACKEND_ENABLED, refetch)
  const [use] = useMutation(USE_STORAGE_BACKEND_FOR_NEW_FILES, refetch)
  const [remove] = useMutation(REMOVE_STORAGE_BACKEND, refetch)
  const [dialog, setDialog] = useState<OpenDialog | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)

  const backends = data?.storageBackends ?? []
  const types = typeData?.storageBackendTypes ?? []
  const chosen = backends.find((b) => b.id === dialog?.id)
  const id = chosen?.id ?? ""
  const name = chosen?.name ?? ""
  const close = () => setDialog(null)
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
        <p className="max-w-xl text-sm text-muted-foreground">
          Where this server keeps the contents of files. New files go to one of
          them, and files that are there already stay where they are.
        </p>
        {types.length > 0 && (
          <div className="ml-auto">
            <Button onClick={() => setDialog({ kind: "setup" })}>
              <Plus className="size-4" />
              <span>Add storage</span>
            </Button>
          </div>
        )}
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
        <BackendsTable backends={backends} onAction={handleAction} />
      )}

      {dialog?.kind === "setup" && (
        <SetupWizard
          types={types}
          backend={chosen}
          onAdded={(added) => setDialog({ kind: "setup", id: added })}
          onClose={close}
        />
      )}
      {isOpen("info") && (
        <BackendInfoDialog
          backend={chosen!}
          type={types.find((t) => t.id === chosen!.type)}
          onClose={close}
        />
      )}
      <NamePromptModal
        isOpen={isOpen("rename")}
        onClose={close}
        title="Rename storage"
        initialValue={name}
        onSubmit={async (next) => {
          await rename({ variables: { id, name: next } })
        }}
      />
      <ConfirmModal
        isOpen={isOpen("use")}
        onClose={close}
        title={`Use ${name} for new files?`}
        description="New files of everyone go there from now on. Files that are there already stay where they are, so keep the other storage too."
        confirmLabel="Use for new files"
        onConfirm={() => use({ variables: { id } })}
      />
      <ConfirmModal
        isOpen={isOpen("disable")}
        onClose={close}
        title={`Disable ${name}?`}
        description="It gets no new files. The files in it still open."
        confirmLabel="Disable"
        onConfirm={() => setEnabled({ variables: { id, enabled: false } })}
      />
      <ConfirmModal
        isOpen={isOpen("remove")}
        onClose={close}
        title={`Remove ${name}?`}
        description="The server forgets it and its settings. That only works while no files are in it. Whatever was made for it at the provider stays there."
        confirmLabel="Remove"
        destructive
        onConfirm={() => remove({ variables: { id } })}
      />
    </div>
  )
}
