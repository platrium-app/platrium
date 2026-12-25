import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { AppWindow, CircleAlertIcon, Plus, ShieldCheck } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { errorMessage } from "@/lib/errors"
import { ConduitDocsLink } from "./ConduitNote"
import { WorkspaceAppDialog } from "./WorkspaceAppDialog"
import { WorkspaceAppsTable, type AppAction } from "./WorkspaceAppsTable"
import {
  CHECK_WORKSPACE_APP,
  DELETE_WORKSPACE_APP,
  SET_WORKSPACE_APP_ENABLED,
  WORKSPACE_APPS,
  type WorkspaceAppNode,
} from "./workspaceQueries"

type OpenDialog =
  | { kind: "create" }
  | { kind: "edit" | "disable" | "delete"; app: WorkspaceAppNode }

/** The WorkSpace apps in which the organization's people open files. */
export default function AdminWorkspaceView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Platrium WorkSpace", icon: AppWindow },
  ])

  const { data, loading, error } = useQuery(WORKSPACE_APPS, {
    fetchPolicy: "cache-and-network",
  })
  const [setEnabled] = useMutation(SET_WORKSPACE_APP_ENABLED)
  const [check, { loading: checking }] = useMutation(CHECK_WORKSPACE_APP)
  const [remove] = useMutation(DELETE_WORKSPACE_APP, {
    refetchQueries: ["WorkspaceApps"],
    awaitRefetchQueries: true,
  })
  const [dialog, setDialog] = useState<OpenDialog | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)

  const apps = data?.workspaceApps ?? []
  const target = dialog && "app" in dialog ? dialog.app : null

  const handleAction = async (action: AppAction, app: WorkspaceAppNode) => {
    setActionError(null)
    if (action !== "enable" && action !== "check") {
      setDialog({ kind: action, app })
      return
    }
    try {
      await (action === "check"
        ? check({ variables: { id: app.id } })
        : setEnabled({ variables: { id: app.id, enabled: true } }))
    } catch (err) {
      setActionError(`${app.name}: ${errorMessage(err)}`)
    }
  }

  const add = (
    <Button onClick={() => setDialog({ kind: "create" })}>
      <Plus className="size-4" />
      <span>Add WorkSpace app</span>
    </Button>
  )

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the apps"
          description={error.message}
        />
      ) : !data?.workspaceReady ? (
        <PlaceholderView
          icon={AppWindow}
          title="Platrium WorkSpace isn't set up"
          description="WorkSpace apps open and save files through Platrium Conduit. The administrator of this server has to run it, and set PLATRIUM_CONDUIT_URL to its address."
          action={
            <p className="text-sm">
              <ConduitDocsLink />
            </p>
          }
        />
      ) : apps.length === 0 ? (
        <PlaceholderView
          icon={AppWindow}
          title="No compatible apps yet"
          description="Add an app that works with Platrium WorkSpace, such as a WOPI server, and people can open and edit their files right here."
          action={add}
        />
      ) : (
        <>
          <div className="flex shrink-0 flex-wrap items-center gap-2 pb-3">
            <p className="max-w-xl text-sm text-muted-foreground">
              Files open in these WorkSpace apps, right inside Platrium. If
              several can open a file, the one that was added first does.
            </p>
            <div className="ml-auto flex items-center gap-3">
              {checking && <Spinner className="size-4 text-muted-foreground" />}
              {add}
            </div>
          </div>
          {actionError && (
            <p className="shrink-0 pb-2 text-sm font-medium text-destructive">
              {actionError}
            </p>
          )}
          <WorkspaceAppsTable apps={apps} onAction={handleAction} />
        </>
      )}

      {(dialog?.kind === "create" || dialog?.kind === "edit") && (
        <WorkspaceAppDialog
          app={target ?? undefined}
          onClose={() => setDialog(null)}
        />
      )}
      <ConfirmModal
        isOpen={dialog?.kind === "disable"}
        onClose={() => setDialog(null)}
        title={`Disable ${target?.name}?`}
        description="Files stop opening in it until it is enabled again. Whoever has a file open in it can go on."
        confirmLabel="Disable"
        destructive
        onConfirm={() =>
          setEnabled({ variables: { id: target!.id, enabled: false } })
        }
      />
      <ConfirmModal
        isOpen={dialog?.kind === "delete"}
        onClose={() => setDialog(null)}
        title={`Delete ${target?.name}?`}
        description="Files stop opening in it. The files themselves stay as they are."
        confirmLabel="Delete"
        destructive
        onConfirm={() => remove({ variables: { id: target!.id } })}
      />
    </div>
  )
}
