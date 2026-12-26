import { CopyButton } from "@/components/custom/CopyButton"
import { Label } from "@/components/ui/label"

/** The address to register with an identity provider as an allowed redirect (callback) URL. */
export function RedirectUriBox({ uri }: { uri: string }) {
  return (
    <div className="flex flex-col gap-2 rounded-lg border bg-muted/40 p-3">
      <Label>Redirect (callback) URL</Label>
      <div className="flex items-center gap-2">
        <code className="min-w-0 flex-1 text-xs break-all select-all">
          {uri}
        </code>
        <CopyButton text={uri} label="Copy redirect URL" />
      </div>
      <p className="text-xs text-muted-foreground">
        Add this to your provider's allowed callback URLs (Auth0: Allowed
        Callback URLs).
      </p>
    </div>
  )
}
