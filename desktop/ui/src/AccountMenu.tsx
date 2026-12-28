import { useState } from "react"
import { Check, LogOut, Plus } from "lucide-react"
import {
  Avatar,
  AvatarFallback,
  ConfirmModal,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  PlatriumLogo,
  ThemeSwitch,
} from "web"
import { signOut, type Account, type AccountStatus } from "./native"
import { TopBar } from "./TopBar"
import { useProfile } from "./useProfile"

function Picture({ name }: { name: string }) {
  const words = name.split(/[\s@]+/).filter(Boolean)
  const initials = words.length > 1 ? words[0][0] + words[1][0] : name.slice(0, 2)
  return (
    <Avatar>
      <AvatarFallback>{initials.toUpperCase()}</AvatarFallback>
    </Avatar>
  )
}

function Person({ account }: { account: Account }) {
  const { name, organization } = useProfile(account)
  return (
    <>
      <Picture name={name} />
      <span className="grid min-w-0 flex-1 text-left leading-tight" title={`${account.email}, ${account.server}`}>
        <span className="truncate text-sm font-medium">{name}</span>
        <span className="truncate text-xs font-normal text-muted-foreground">{organization}</span>
      </span>
    </>
  )
}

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
  const { name, organization } = useProfile(account)
  const host = new URL(account.server).host
  const connection = !status
    ? host
    : status.problem === "unreachable"
      ? "Server unavailable"
      : status.problem === "signed-out"
        ? "Signed out"
        : `Connected to ${host}`
  const [leaving, setLeaving] = useState(false)
  return (
    <TopBar className="border-b">
      <PlatriumLogo className="size-7 shrink-0" />
      <div className="min-w-0 flex-1 leading-tight">
        <h1 className="truncate font-semibold tracking-tight">{organization}</h1>
        <p className="truncate text-xs text-muted-foreground">{connection}</p>
      </div>
      <DropdownMenu>
        <DropdownMenuTrigger
          aria-label={`Account of ${name}`}
          className="rounded-full transition-opacity outline-none hover:opacity-80 focus-visible:ring-3 focus-visible:ring-ring/50"
        >
          <Picture name={name} />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-72">
          <DropdownMenuGroup>
            {all.map((a) => (
              <DropdownMenuItem key={a.key} onClick={() => onChoose(a.key)}>
                <Person account={a} />
                {a.key === account.key && <Check aria-label="Shown now" />}
              </DropdownMenuItem>
            ))}
            <DropdownMenuItem onClick={onAdd}>
              <Plus />
              Add an account
            </DropdownMenuItem>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <ThemeSwitch />
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuItem onClick={() => setLeaving(true)}>
              <LogOut />
              Sign out
            </DropdownMenuItem>
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <ConfirmModal
        isOpen={leaving}
        onClose={() => setLeaving(false)}
        onConfirm={() => signOut(account.key).then(onSignedOut)}
        title="Sign out on this computer?"
        description={`The files of ${account.email} will no longer be shown here. Files with changes that were not sent yet are kept in a folder of their own.`}
        confirmLabel="Sign out"
        destructive
      />
    </TopBar>
  )
}
