import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import {
  CircleAlertIcon,
  KeyRound,
  LockOpen,
  MoreHorizontal,
  Power,
  RefreshCw,
  ShieldCheck,
} from "lucide-react"
import { useNavigate } from "react-router-dom"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { formatAgo, formatDateTime } from "@/lib/format"
import { cn } from "@/lib/utils"
import { EnterpriseButton } from "../license/EnterpriseButton"
import {
  DISABLE_PROVISIONING,
  PROVISIONING,
  type ProvisioningProvider,
} from "./provisioningQueries"
import { TokenDialog } from "./TokenDialog"

// 12 columns; the last is for what can be done (see UsersTable).
const COL = {
  provider: "col-span-7 sm:col-span-4",
  status: "hidden sm:col-span-2 sm:block",
  manages: "hidden md:col-span-2 md:block",
  sync: "hidden sm:col-span-3 sm:block md:col-span-2",
  action: "col-span-5 sm:col-span-3 md:col-span-2",
}

type OpenDialog = { kind: "token" | "off"; provider: ProvisioningProvider }

/** Which identity providers manage their users and groups by themselves. */
export default function AdminProvisioningView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "SCIM Provisioning", icon: RefreshCw },
  ])
  const navigate = useNavigate()
  const { data, error } = useQuery(PROVISIONING, {
    fetchPolicy: "cache-and-network",
  })
  const [disable] = useMutation(DISABLE_PROVISIONING)
  const [dialog, setDialog] = useState<OpenDialog | null>(null)
  const close = () => setDialog(null)

  if (!data) {
    return error ? (
      <PlaceholderView
        icon={CircleAlertIcon}
        variant="error"
        title="Couldn't load provisioning"
        description={error.message}
      />
    ) : (
      <div className="flex flex-1 items-center justify-center">
        <Spinner className="size-6 text-muted-foreground" />
      </div>
    )
  }

  const { url, providers } = data.provisioning
  if (providers.length === 0) {
    return (
      <PlaceholderView
        icon={RefreshCw}
        title="No identity provider yet"
        description="Add one, such as Okta or Microsoft Entra. Then it can manage your users and groups over SCIM."
        action={
          <Button onClick={() => navigate("/admin/identity-providers")}>
            Identity providers
          </Button>
        }
      />
    )
  }

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <p className="px-1 pt-1 pb-3 text-sm text-muted-foreground">
        Let an identity provider add, change and disable its users and groups
        over SCIM.
      </p>
      <div className="grid grid-cols-12 gap-2 border-b px-4 py-3 text-sm font-medium text-muted-foreground select-none">
        <div className={COL.provider}>Provider</div>
        <div className={COL.status}>Status</div>
        <div className={COL.manages}>Manages</div>
        <div className={COL.sync}>Last sync</div>
        <div className={COL.action} />
      </div>
      <div className="w-full flex-1 overflow-auto">
        {providers.map((p) => (
          <div
            key={p.id}
            className="grid min-h-14 grid-cols-12 items-center gap-2 border-b px-4 py-2.5 text-sm text-foreground/90"
          >
            <div
              className={cn("flex min-w-0 items-center gap-3", COL.provider)}
            >
              <LockOpen className="size-4 shrink-0 text-muted-foreground" />
              <span className="truncate font-medium">{p.name}</span>
            </div>
            <div className={COL.status}>
              <Badge variant={p.enabled ? "success" : "outline"}>
                {p.enabled ? "On" : "Off"}
              </Badge>
            </div>
            <div className={cn("text-xs text-muted-foreground", COL.manages)}>
              {count(p.userCount, "user")}, {count(p.groupCount, "group")}
            </div>
            <div className={cn("text-xs text-muted-foreground", COL.sync)}>
              {p.lastUsedAt ? (
                <span title={formatDateTime(p.lastUsedAt)}>
                  {formatAgo(p.lastUsedAt)}
                </span>
              ) : (
                "Never"
              )}
            </div>
            <div className={cn("flex justify-end", COL.action)}>
              {p.enabled ? (
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <Button
                        variant="ghost"
                        size="icon"
                        className="size-7"
                        aria-label={`Actions for ${p.name}`}
                      />
                    }
                  >
                    <MoreHorizontal className="size-4 text-muted-foreground" />
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="min-w-40">
                    <DropdownMenuItem
                      onClick={() => setDialog({ kind: "token", provider: p })}
                    >
                      <KeyRound />
                      Connection
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      onClick={() => setDialog({ kind: "off", provider: p })}
                    >
                      <Power />
                      Turn off
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              ) : (
                <EnterpriseButton
                  variant="outline"
                  size="sm"
                  aria-label={`Set up ${p.name}`}
                  onClick={() => setDialog({ kind: "token", provider: p })}
                >
                  Set up
                </EnterpriseButton>
              )}
            </div>
          </div>
        ))}
      </div>

      {dialog?.kind === "token" && (
        <TokenDialog provider={dialog.provider} url={url} onClose={close} />
      )}
      {dialog?.kind === "off" && (
        <ConfirmModal
          isOpen
          onClose={close}
          onConfirm={() =>
            disable({ variables: { providerId: dialog.provider.id } })
          }
          title={`Turn off provisioning for “${dialog.provider.name}”?`}
          description="Its token stops working. Users and groups stay as they are."
          confirmLabel="Turn off"
          destructive
        />
      )}
    </div>
  )
}

const count = (n: number, what: string) =>
  `${n.toLocaleString()} ${what}${n === 1 ? "" : "s"}`
