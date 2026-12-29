import { useState, type ReactNode } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { Users, X } from "lucide-react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { NextPage } from "@/components/custom/NextPage"
import { PeoplePicker } from "@/components/modals/share/PeoplePicker"
import { initials, type Subject } from "@/components/modals/share/shareUtils"
import { Avatar, AvatarFallback } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import type { GroupMembersInput } from "@/graphql/graphql"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import {
  ADD_GROUP_MEMBERS,
  GROUP_MEMBERS,
  REMOVE_GROUP_MEMBERS,
  type AdminGroupNode,
} from "./groupQueries"
import { peopleCount } from "./peopleCount"

const PAGE_SIZE = 50

/** Who is in a group: people, and other groups with everybody in them. */
export function GroupMembersDialog({
  group,
  onClose,
}: {
  group: AdminGroupNode
  onClose: () => void
}) {
  const { data, error, fetchMore } = useQuery(GROUP_MEMBERS, {
    variables: { groupId: group.id, first: PAGE_SIZE },
    fetchPolicy: "cache-and-network",
  })
  // A group can be in others that are on the page, so their numbers change too.
  const refetch = {
    refetchQueries: ["GroupMembers", "AdminGroups"],
    awaitRefetchQueries: true,
  }
  const [addMembers, adding] = useMutation(ADD_GROUP_MEMBERS, refetch)
  const [removeMembers, removing] = useMutation(REMOVE_GROUP_MEMBERS, refetch)
  const [selected, setSelected] = useState<Subject[]>([])
  const [failed, setFailed] = useState<string | null>(null)
  const busy = adding.loading || removing.loading

  const groups = data?.adminGroups.edges.map((e) => e.node) ?? []
  const people = data?.adminUsers.edges.map((e) => e.node) ?? []
  const page = data?.adminUsers.pageInfo
  const isTaken = (s: Subject) =>
    s.id === group.id ||
    (s.type === "GROUP" ? groups : people).some((m) => m.id === s.id)

  const run = async (change: () => Promise<unknown>) => {
    setFailed(null)
    try {
      await change()
    } catch (err) {
      setFailed(errorMessage(err))
    }
  }

  const add = () => {
    const ids = (type: string) =>
      selected.filter((s) => s.type === type).map((s) => s.id)
    return run(async () => {
      await addMembers({
        variables: {
          id: group.id,
          members: { userIds: ids("USER"), groupIds: ids("GROUP") },
        },
      })
      setSelected([])
    })
  }

  const removeButton = (name: string, members: GroupMembersInput) =>
    group.editable && (
      <Button
        variant="ghost"
        size="icon"
        className="size-7 shrink-0 text-muted-foreground"
        aria-label={`Remove ${name}`}
        disabled={busy}
        onClick={() =>
          run(() => removeMembers({ variables: { id: group.id, members } }))
        }
      >
        <X className="size-4" />
      </Button>
    )

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-md")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle className="truncate pr-8">{group.name}</DialogTitle>
          <DialogDescription>
            {group.source.isLocal
              ? "Share with this group to share with everybody in it."
              : `Managed by ${group.source.name}.`}
          </DialogDescription>
        </DialogHeader>
        {group.editable && (
          <div className="flex shrink-0 items-start gap-2 px-6 py-1">
            <div className="min-w-0 flex-1">
              <PeoplePicker
                selected={selected}
                onChange={setSelected}
                isTaken={isTaken}
                disabled={busy}
              />
            </div>
            <Button onClick={add} disabled={busy || selected.length === 0}>
              {adding.loading && <Spinner className="size-4" />}
              Add
            </Button>
          </div>
        )}
        {failed && <p className={dialogLayout.error}>{failed}</p>}
        <div className="min-h-40 flex-1 overflow-y-auto px-6 pt-3 pb-6">
          {!data ? (
            <div className="flex h-32 items-center justify-center text-sm text-muted-foreground">
              {error ? error.message : <Spinner className="size-5" />}
            </div>
          ) : groups.length + people.length === 0 ? (
            <div className="flex h-32 items-center justify-center text-sm text-muted-foreground">
              Nobody is in this group yet
            </div>
          ) : (
            <>
              {groups.map((g) => (
                <Member
                  key={g.id}
                  icon={<Users className="size-4" />}
                  name={g.name}
                  detail={peopleCount(g.userCount)}
                  action={removeButton(g.name, { groupIds: [g.id] })}
                />
              ))}
              {people.map((u) => (
                <Member
                  key={u.id}
                  icon={initials(u.displayName)}
                  name={u.displayName}
                  detail={u.email}
                  disabled={u.disabled}
                  action={removeButton(u.displayName, { userIds: [u.id] })}
                />
              ))}
              {page?.hasNextPage && page.endCursor && (
                <NextPage
                  key={page.endCursor}
                  load={() =>
                    fetchMore({ variables: { after: page.endCursor } })
                  }
                />
              )}
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Member({
  icon,
  name,
  detail,
  disabled,
  action,
}: {
  icon: ReactNode
  name: string
  detail: string
  disabled?: boolean
  action: ReactNode
}) {
  return (
    <div className="flex items-center gap-3 py-2">
      <Avatar>
        <AvatarFallback>{icon}</AvatarFallback>
      </Avatar>
      <div className="min-w-0 flex-1 leading-tight">
        <div className="truncate text-sm font-medium">{name}</div>
        <div className="truncate text-xs text-muted-foreground">{detail}</div>
      </div>
      {disabled && <Badge variant="destructive">Disabled</Badge>}
      {action}
    </div>
  )
}
