import { useState, type ComponentProps } from "react"
import { useMutation } from "@apollo/client/react"
import { FormDialog } from "@/components/custom/FormDialog"
import { LimitField } from "@/components/storage/LimitField"
import { bytesOf, draftOf } from "@/components/storage/limit"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { CREATE_TENANT, UPDATE_TENANT, type TenantNode } from "./tenantQueries"

const LIMIT_HINT = "For all of its drives together, with old versions of files."

/** "Acme Corp." becomes "acme-corp". */
function aliasFrom(name: string): string {
  return name
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .slice(0, 63)
    .replace(/^-|-$/g, "")
}

/** Adds an organization together with its first administrator. */
export function CreateTenantDialog({ onClose }: { onClose: () => void }) {
  const [create] = useMutation(CREATE_TENANT, {
    refetchQueries: ["Tenants"],
    awaitRefetchQueries: true,
  })
  const [name, setName] = useState("")
  // It follows the name until somebody types another one.
  const [alias, setAlias] = useState<string | null>(null)
  const [adminName, setAdminName] = useState("")
  const [adminEmail, setAdminEmail] = useState("")
  const [adminPassword, setAdminPassword] = useState("")
  const [limit, setLimit] = useState(() => draftOf(null))
  const shownAlias = alias ?? aliasFrom(name)

  return (
    <FormDialog
      title="Add tenant"
      description="A tenant is an organization with its own people and drives. It shares nothing with the others on this server."
      submitLabel="Add tenant"
      onClose={onClose}
      onSubmit={() =>
        create({
          variables: {
            input: {
              name,
              alias: shownAlias,
              adminName,
              adminEmail,
              adminPassword,
              storageLimit: bytesOf(limit),
            },
          },
        })
      }
    >
      {(saving) => (
        <>
          <TextField label="Name" value={name} onText={setName} autoFocus disabled={saving} />
          <TextField
            label="Alias"
            hint={`Its people sign in at ${window.location.origin}/login/${shownAlias || "alias"}. It can't be changed later.`}
            value={shownAlias}
            onText={setAlias}
            minLength={2}
            maxLength={63}
            pattern="[a-z0-9]+(-[a-z0-9]+)*"
            title="Lowercase letters, digits, and single hyphens between them"
            autoCapitalize="none"
            spellCheck={false}
            disabled={saving}
          />
          <LimitField label="Storage limit" hint={LIMIT_HINT} value={limit} onChange={setLimit} disabled={saving} />
          <h3 className="pt-2 text-sm font-medium text-muted-foreground">First administrator</h3>
          <TextField label="Name" value={adminName} onText={setAdminName} autoComplete="off" disabled={saving} />
          <TextField
            label="Email"
            type="email"
            value={adminEmail}
            onText={setAdminEmail}
            autoComplete="off"
            disabled={saving}
          />
          <TextField
            label="Password"
            hint="At least 8 characters. Pass it on to them yourself: no email is sent."
            type="password"
            value={adminPassword}
            onText={setAdminPassword}
            minLength={8}
            autoComplete="new-password"
            disabled={saving}
          />
        </>
      )}
    </FormDialog>
  )
}

/** Changes the name and the limit of an organization. */
export function EditTenantDialog({
  tenant,
  onClose,
}: {
  tenant: TenantNode
  onClose: () => void
}) {
  const [update] = useMutation(UPDATE_TENANT)
  const [name, setName] = useState(tenant.name)
  const [limit, setLimit] = useState(() => draftOf(tenant.storageLimit))

  return (
    <FormDialog
      title="Edit tenant"
      description="If it already stores more than its limit, nothing is deleted, but it can't add anything."
      onClose={onClose}
      onSubmit={() =>
        update({ variables: { id: tenant.id, name, storageLimit: bytesOf(limit) } })
      }
    >
      {(saving) => (
        <>
          <TextField label="Name" value={name} onText={setName} disabled={saving} />
          <LimitField label="Storage limit" hint={LIMIT_HINT} value={limit} onChange={setLimit} disabled={saving} />
        </>
      )}
    </FormDialog>
  )
}

function TextField({
  label,
  hint,
  onText,
  ...props
}: ComponentProps<typeof Input> & {
  label: string
  hint?: string
  onText: (text: string) => void
}) {
  return (
    <Label className="flex flex-col items-stretch gap-2">
      {label}
      <Input required {...props} onChange={(e) => onText(e.target.value)} />
      {hint && <span className="text-xs font-normal break-words text-muted-foreground">{hint}</span>}
    </Label>
  )
}
