import { useState, type FormEvent } from "react"
import { useMutation } from "@apollo/client/react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import type { WorkspaceProtocol } from "@/graphql/graphql"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { NeedsConduit } from "./ConduitNote"
import { PROTOCOLS, protocolLabels } from "./protocols"
import {
  CREATE_WORKSPACE_APP,
  UPDATE_WORKSPACE_APP,
  type WorkspaceAppNode,
} from "./workspaceQueries"

/** Adds an app, or edits one. The server asks the app what it opens before it saves. */
export function WorkspaceAppDialog({
  app,
  onClose,
}: {
  /** The app to edit; omitted to add one. */
  app?: WorkspaceAppNode
  onClose: () => void
}) {
  const [create, creating] = useMutation(CREATE_WORKSPACE_APP, {
    refetchQueries: ["WorkspaceApps"],
    awaitRefetchQueries: true,
  })
  const [update, updating] = useMutation(UPDATE_WORKSPACE_APP)
  const loading = creating.loading || updating.loading
  const [name, setName] = useState(app?.name ?? "")
  const [url, setUrl] = useState(app?.url ?? "")
  const [protocol, setProtocol] = useState<WorkspaceProtocol>(
    app?.protocol ?? "WOPI"
  )
  const type = PROTOCOLS[protocol]
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    const input = { name, protocol, url }
    try {
      await (app
        ? update({ variables: { id: app.id, input } })
        : create({ variables: { input } }))
      onClose()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !loading && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle>
            {app ? `Edit ${app.name}` : "Add WorkSpace App"}
          </DialogTitle>
          <DialogDescription>
            Connect an app that works with Platrium WorkSpace. Platrium asks it
            which files it can open.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>
            <div className="flex flex-col gap-2">
              <Label htmlFor="app-type">Type</Label>
              <Select
                value={protocol}
                onValueChange={(v) => v && setProtocol(v)}
                items={protocolLabels}
                disabled={loading}
              >
                <SelectTrigger id="app-type" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {Object.entries(protocolLabels).map(([value, label]) => (
                      <SelectItem key={value} value={value}>
                        {label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            {type.needsConduit && <NeedsConduit protocol={protocol} />}
            <div className="flex flex-col gap-2">
              <Label htmlFor="app-name">App name</Label>
              <Input
                id="app-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                maxLength={60}
                placeholder="Ex. Document Editor"
                disabled={loading}
                required
                autoFocus
              />
              <p className="text-xs text-muted-foreground">
                Shown to people, as "Edit in {name || "…"}".
              </p>
            </div>
            <div className="flex flex-col gap-2">
              <Label htmlFor="app-url">Address</Label>
              <Input
                id="app-url"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder={type.urlPlaceholder}
                disabled={loading}
                required
              />
              <p className="text-xs text-muted-foreground">
                Both Platrium's server and people's browsers have to reach it.
              </p>
            </div>
          </div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button
              type="button"
              variant="outline"
              onClick={onClose}
              disabled={loading}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={loading}>
              {loading && <Spinner className="mr-2 size-4" />}
              {app ? "Save changes" : "Add app"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
