import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { CopyButton } from "@/components/custom/CopyButton"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { formatDateTime } from "@/lib/format"
import {
  CREATE_PROVISIONING_TOKEN,
  type ProvisioningProvider,
} from "./provisioningQueries"

/** What to enter at the identity provider. The token is made here and shown only now. */
export function TokenDialog({
  provider,
  url,
  onClose,
}: {
  provider: ProvisioningProvider
  url: string
  onClose: () => void
}) {
  const [create, { loading }] = useMutation(CREATE_PROVISIONING_TOKEN)
  const [token, setToken] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  const submit = async () => {
    setError(null)
    try {
      const { data } = await create({ variables: { providerId: provider.id } })
      setToken(data?.createProvisioningToken.token ?? null)
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !loading && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="pr-8 break-words">
            Connect {provider.name}
          </DialogTitle>
          <DialogDescription>
            Enter these in the SCIM settings of your identity provider.
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-w-0 flex-col gap-4">
          <Value label="Address" text={url} />
          {token ? (
            <Value
              label="Bearer token"
              text={token}
              hint="Copy it now. It can't be shown again."
            />
          ) : (
            <div className="flex flex-col gap-2">
              <Label>Bearer token</Label>
              <div className="flex items-center justify-between gap-3 rounded-lg border bg-muted/40 px-3 py-2">
                <span className="min-w-0 truncate text-xs text-muted-foreground">
                  {provider.enabled
                    ? `${provider.tokenPrefix}…, created ${formatDateTime(provider.tokenCreatedAt)}`
                    : "None yet"}
                </span>
                <Button
                  size="sm"
                  variant={provider.enabled ? "outline" : "default"}
                  onClick={submit}
                  disabled={loading}
                >
                  {loading && <Spinner />}
                  {provider.enabled ? "Replace token" : "Create token"}
                </Button>
              </div>
              {provider.enabled && (
                <p className="text-xs text-muted-foreground">
                  The old token stops working right away.
                </p>
              )}
            </div>
          )}
          {error && (
            <p className="text-sm font-medium text-destructive">{error}</p>
          )}
          <p className="text-xs text-muted-foreground">
            <code>externalId</code> must be the ID that people sign in with. In
            Microsoft Entra, map it to <code>objectId</code> and set “People are
            known by” of the identity provider to the object ID.
          </p>
        </div>
        <DialogFooter>
          <Button
            variant={token ? "default" : "outline"}
            onClick={onClose}
            disabled={loading}
          >
            {token ? "Done" : "Close"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function Value({
  label,
  text,
  hint,
}: {
  label: string
  text: string
  hint?: string
}) {
  return (
    <div className="flex flex-col gap-2">
      <Label>{label}</Label>
      <div className="flex items-center gap-3 rounded-lg border bg-muted/40 px-3 py-2">
        <code className="min-w-0 flex-1 text-xs break-all select-all">
          {text}
        </code>
        <CopyButton text={text} label={`Copy ${label.toLowerCase()}`} />
      </div>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  )
}
