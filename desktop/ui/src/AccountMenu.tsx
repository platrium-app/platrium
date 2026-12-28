import { useState } from "react"
import { Check, ChevronsUpDown, ExternalLink, LogOut, Plus } from "lucide-react"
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
  ThemeSwitch,
} from "web"
import { openWeb, signOut, type Account } from "./native"

function Person({ account }: { account: Account }) {
  return (
    <>
      <Avatar>
        <AvatarFallback>{account.email.slice(0, 2).toUpperCase()}</AvatarFallback>
      </Avatar>
      <span className="grid min-w-0 flex-1 text-left leading-tight">
        <span className="truncate text-sm font-medium">{account.email}</span>
        <span className="truncate text-xs font-normal text-muted-foreground">{account.server.replace(/^https:\/\//, "")}</span>
      </span>
    </>
  )
}

export function AccountMenu({
  all,
  account,
  onChoose,
  onAdd,
  onSignedOut,
}: {
  all: Account[]
  account: Account
  onChoose: (key: string) => void
  onAdd: () => void
  /** With what went wrong, if something did. */
  onSignedOut: (warning: string | null) => void
}) {
  const [leaving, setLeaving] = useState(false)
  return (
    <header className="border-b p-2">
      <DropdownMenu>
        <DropdownMenuTrigger className="flex w-full items-center gap-3 rounded-2xl p-2 outline-none hover:bg-muted focus-visible:ring-3 focus-visible:ring-ring/30">
          <Person account={account} />
          <ChevronsUpDown className="size-4 shrink-0 text-muted-foreground" />
        </DropdownMenuTrigger>
        <DropdownMenuContent>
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
            <DropdownMenuItem onClick={() => void openWeb(account.key, "/")}>
              <ExternalLink />
              Open the web app
            </DropdownMenuItem>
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
    </header>
  )
}
