import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { Instructions } from "@/components/server-form/Instructions"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import { CREATE_STORAGE_WEBHOOK_TOKEN } from "./backendQueries"
import { nameOf, type BackendNode, type StepNode } from "./types"

/** How the storage gets to know the webhook, with a token that is made here and shown only now. */
export function WebhookInstructions({
  backend,
  step,
}: {
  backend: BackendNode
  step: StepNode
}) {
  const [create, { loading }] = useMutation(CREATE_STORAGE_WEBHOOK_TOKEN, {
    refetchQueries: ["StorageBackends"],
  })
  const [token, setToken] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const hasOne = Boolean(backend.webhook?.tokenCreatedAt)

  const submit = async () => {
    setError(null)
    try {
      const { data } = await create({ variables: { id: backend.id } })
      setToken(data?.createStorageWebhookToken ?? null)
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <>
      <div className="flex flex-col items-start gap-2 text-sm">
        {token ? (
          <p>
            The token is in the text below. It is shown only now, so finish this
            before you close the window.
          </p>
        ) : (
          <>
            <p>
              {hasOne
                ? "There is a token already, which can't be shown again. If you still need it, create a new one."
                : "The storage needs a token, so that nobody else can report files."}
            </p>
            <Button
              type="button"
              variant={hasOne ? "outline" : "default"}
              size="sm"
              disabled={loading}
              onClick={submit}
            >
              {loading && <Spinner />}
              {hasOne ? "Create a new token" : "Create token"}
            </Button>
          </>
        )}
        {error && <p className="font-medium text-destructive">{error}</p>}
      </div>
      {(token || hasOne) && (
        <Instructions
          instructions={step.instructions}
          values={token ? { token } : {}}
        />
      )}
    </>
  )
}

/** Replaces the token of a storage that is set up. */
export function WebhookDialog({
  backend,
  onClose,
}: {
  backend: BackendNode
  onClose: () => void
}) {
  const step = backend.steps.find((s) => s.webhook)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="pr-8 break-words">
            Webhook of {nameOf(backend)}
          </DialogTitle>
          <DialogDescription>
            {backend.webhook?.replacing
              ? "The storage still uses its old token. That works until it uses the new one."
              : "After you create a new token, the old one works until the storage uses the new one."}
          </DialogDescription>
        </DialogHeader>
        <div className={cn(dialogLayout.body, "gap-4")}>
          {step && <WebhookInstructions backend={backend} step={step} />}
        </div>
        <DialogFooter className={dialogLayout.footer}>
          <Button onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
