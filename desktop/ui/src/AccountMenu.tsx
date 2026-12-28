import { useEffect, useState } from "react"
import { Check, LogOut, MoreVertical, Plus, Settings } from "lucide-react"
import { useNavigate } from "react-router-dom"
import {
  ConfirmModal,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  ThemeSwitch,
} from "web"
import { setTitle, signOut, type Account, type AccountStatus } from "./native"
import { Picture } from "./Picture"
import { profileOf, useProfile } from "./useProfile"

function Person({ name, below }: { name: string; below: string }) {
  return (
    <>
      <Picture name={name} />
      <span className="grid min-w-0 flex-1 text-left text-sm leading-tight">
        <span className="truncate font-medium">{name}</span>
        <span className="truncate text-xs font-normal text-muted-foreground">{below}</span>
      </span>
    </>
  )
}

/** Below the sidebar: who is signed in where, and the other accounts. */
export function AccountMenu({
  all,
  account,
  status,
  onChoose,
  onAdd,
  onSignedOut,
}: {
  all: Account[]
  account: Account
  /** Nothing if there is no agent that could know. */
  status?: AccountStatus
  onChoose: (key: string) => void
  onAdd: () => void
  /** With what went wrong, if something did. */
  onSignedOut: (warning: string | null) => void
}) {
  const navigate = useNavigate()
  const { name, organization } = useProfile(account)
  useEffect(() => void setTitle(`Platrium (${organization})`), [organization])
  const [leaving, setLeaving] = useState(false)
  const host = new URL(account.server).host
  const connection = !status
    ? host
    : status.problem === "unreachable"
      ? "Server unavailable"
      : status.problem === "signed-out"
        ? "Signed out"
        : `Connected to ${host}`
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger className="w-full outline-none">
            <SidebarMenuButton render={<div />} size="lg">
              <Person name={name} below={connection} />
              <MoreVertical className="ml-auto size-4" />
            </SidebarMenuButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent side="top" align="start" className="w-72">
            <DropdownMenuGroup>
              {all.map((a) => {
                const isShown = a.key === account.key
                const { name, organization } = profileOf(a)
                return (
                  <DropdownMenuItem key={a.key} title={`${a.email}, ${a.server}`} onClick={() => isShown || onChoose(a.key)}>
                    <Person name={name} below={organization} />
                    {isShown && <Check aria-label="Shown now" />}
                  </DropdownMenuItem>
                )
              })}
              <DropdownMenuItem onClick={onAdd}>
                <Plus />
                Add an account
              </DropdownMenuItem>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <ThemeSwitch />
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuItem onClick={() => navigate("/settings")}>
                <Settings />
                Settings
              </DropdownMenuItem>
              <DropdownMenuItem onClick={() => setLeaving(true)}>
                <LogOut />
                Sign out
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
      <ConfirmModal
        isOpen={leaving}
        onClose={() => setLeaving(false)}
        onConfirm={() => signOut(account.key).then(onSignedOut)}
        title="Sign out on this computer?"
        description={`The files of ${account.email} will no longer be shown here. Files with changes that were not sent yet are kept in a folder of their own.`}
        confirmLabel="Sign out"
        destructive
      />
    </SidebarMenu>
  )
}
