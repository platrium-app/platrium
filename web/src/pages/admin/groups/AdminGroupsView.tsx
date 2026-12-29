import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { CircleAlertIcon, Plus, Search, ShieldCheck, Users } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { ConfirmModal } from "@/components/modals/ConfirmModal"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { Button } from "@/components/ui/button"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import { useDebouncedValue } from "@/hooks/useDebouncedValue"
import { usePermissions } from "@/hooks/usePermissions"
import { GroupMembersDialog } from "./GroupMembersDialog"
import {
  ADMIN_GROUPS,
  CREATE_GROUP,
  DELETE_GROUP,
  RENAME_GROUP,
  type AdminGroupNode,
} from "./groupQueries"
import { GroupsTable, type GroupAction } from "./GroupsTable"

const PAGE_SIZE = 50

type OpenDialog =
  { kind: "create" } | { kind: GroupAction; group: AdminGroupNode }

/** Groups of people, which things can be shared with. */
export default function AdminGroupsView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Groups", icon: Users },
  ])
  const { can } = usePermissions()
  const [search, setSearch] = useState("")
  const [dialog, setDialog] = useState<OpenDialog | null>(null)
  const query = useDebouncedValue(search.trim())

  const { data, error, fetchMore } = useQuery(ADMIN_GROUPS, {
    variables: { first: PAGE_SIZE, search: query || undefined },
    fetchPolicy: "cache-and-network",
  })
  const refetch = { refetchQueries: ["AdminGroups"], awaitRefetchQueries: true }
  const [createGroup] = useMutation(CREATE_GROUP, refetch)
  const [renameGroup] = useMutation(RENAME_GROUP, refetch)
  const [deleteGroup] = useMutation(DELETE_GROUP, refetch)

  const groups = data?.adminGroups.edges.map((e) => e.node) ?? []
  const page = data?.adminGroups.pageInfo
  const close = () => setDialog(null)

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      <div className="flex shrink-0 flex-wrap items-center gap-2 px-1 pt-1 pb-3">
        <InputGroup className="min-w-52 flex-1 sm:max-w-xs">
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search by name"
            aria-label="Search groups"
          />
        </InputGroup>
        {can("GROUPS_MANAGE") && (
          <Button
            className="ml-auto"
            onClick={() => setDialog({ kind: "create" })}
          >
            <Plus className="size-4" />
            <span>Create group</span>
          </Button>
        )}
      </div>

      {error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load groups"
          description={error.message}
        />
      ) : !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : groups.length === 0 ? (
        <PlaceholderView
          icon={Users}
          title={query ? "No groups match" : "No groups yet"}
          description={
            query
              ? "Try a different search."
              : "Share files and drives with a whole team at once."
          }
        />
      ) : (
        <GroupsTable
          groups={groups}
          next={
            page?.hasNextPage && page.endCursor
              ? {
                  cursor: page.endCursor,
                  load: () =>
                    fetchMore({ variables: { after: page.endCursor } }),
                }
              : undefined
          }
          onAction={(kind, group) => setDialog({ kind, group })}
        />
      )}

      <NamePromptModal
        isOpen={dialog?.kind === "create"}
        onClose={() => setDialog((d) => (d?.kind === "create" ? null : d))}
        title="Create group"
        submitLabel="Create"
        onSubmit={async (name) => {
          const { data } = await createGroup({ variables: { name } })
          // A new group is empty, so the next step is to add people.
          if (data) setDialog({ kind: "members", group: data.createGroup })
        }}
      />
      {dialog?.kind === "rename" && (
        <NamePromptModal
          isOpen
          onClose={close}
          title="Rename group"
          submitLabel="Rename"
          initialValue={dialog.group.name}
          onSubmit={async (name) => {
            await renameGroup({ variables: { id: dialog.group.id, name } })
          }}
        />
      )}
      {dialog?.kind === "members" && (
        <GroupMembersDialog group={dialog.group} onClose={close} />
      )}
      <ConfirmModal
        isOpen={dialog?.kind === "delete"}
        onClose={close}
        title={
          dialog?.kind === "delete" ? `Delete “${dialog.group.name}”?` : ""
        }
        description="Its people stay, but lose access to what is only shared with this group."
        confirmLabel="Delete"
        destructive
        onConfirm={() =>
          dialog?.kind === "delete"
            ? deleteGroup({ variables: { id: dialog.group.id } })
            : Promise.resolve()
        }
      />
    </div>
  )
}
