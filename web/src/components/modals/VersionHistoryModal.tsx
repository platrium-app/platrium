import { useMutation, useQuery } from "@apollo/client/react"
import {
  MoreHorizontal,
  Pencil,
  RotateCcw,
  Trash2,
  TriangleAlert,
} from "lucide-react"
import { useState } from "react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Spinner } from "@/components/ui/spinner"
import { graphql } from "@/graphql"
import type { GetFileVersionsQuery } from "@/graphql/graphql"
import { hasCapability } from "@/lib/capabilities"
import { errorMessage } from "@/lib/errors"
import { formatBytes, formatDateTime } from "@/lib/format"
import { ConfirmModal } from "./ConfirmModal"
import { NamePromptModal } from "./NamePromptModal"
import { ItemName } from "@/components/custom/ItemName"

// The file's own fields are here so that a restore also updates the lists that show it.
const GET_FILE_VERSIONS = graphql(`
  query GetFileVersions($id: ID!) {
    item(id: $id) {
      id
      name
      myCapabilities
      updatedAt
      ... on File {
        size
        mimeType
        versionId
        versions {
          id
          name
          size
          createdAt
          isCurrent
          replacedUnseen
        }
      }
    }
  }
`)

const RESTORE_VERSION = graphql(`
  mutation RestoreFileVersion($fileId: ID!, $versionId: ID!) {
    restoreFileVersion(fileId: $fileId, versionId: $versionId) {
      id
    }
  }
`)

const RENAME_VERSION = graphql(`
  mutation RenameFileVersion($fileId: ID!, $versionId: ID!, $name: String) {
    renameFileVersion(fileId: $fileId, versionId: $versionId, name: $name) {
      id
      name
    }
  }
`)

const DELETE_VERSION = graphql(`
  mutation DeleteFileVersion($fileId: ID!, $versionId: ID!) {
    deleteFileVersion(fileId: $fileId, versionId: $versionId)
  }
`)

type FileItem = Extract<
  NonNullable<GetFileVersionsQuery["item"]>,
  { versions: unknown }
>
type Version = FileItem["versions"][number]

const titleOf = (v: Version) => v.name ?? formatDateTime(v.createdAt)

/** Every saved version of a file, and what can be done with each. Closed while `file` is null. */
export function VersionHistoryModal({
  file,
  onClose,
  onChange,
}: {
  file: { id: string; name: string } | null
  onClose: () => void
  /** The file was changed, as restoring a version does. */
  onChange?: () => void
}) {
  return (
    <Dialog open={!!file} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={dialogLayout.content}>
        {file && <VersionHistory file={file} onChange={onChange} />}
      </DialogContent>
    </Dialog>
  )
}

function VersionHistory({
  file,
  onChange,
}: {
  file: { id: string; name: string }
  onChange?: () => void
}) {
  const { data, loading, error, refetch } = useQuery(GET_FILE_VERSIONS, {
    variables: { id: file.id },
    fetchPolicy: "cache-and-network",
  })
  const [restoreVersion, restoring] = useMutation(RESTORE_VERSION)
  const [renameVersion] = useMutation(RENAME_VERSION)
  const [deleteVersion] = useMutation(DELETE_VERSION)
  const [asking, setAsking] = useState<"rename" | "delete" | null>(null)
  // Kept while its dialog closes, so that the text doesn't change on the way out.
  const [chosen, setChosen] = useState<Version | null>(null)

  const item = data?.item && "versions" in data.item ? data.item : null
  const canEdit = hasCapability(item?.myCapabilities, "EDIT")
  const canDelete = hasCapability(item?.myCapabilities, "DELETE")

  const restore = async (version: Version) => {
    try {
      await restoreVersion({
        variables: { fileId: file.id, versionId: version.id },
      })
    } catch {
      return // shown below the list
    }
    onChange?.()
    await refetch()
  }

  const ask = (what: "rename" | "delete", version: Version) => {
    setChosen(version)
    setAsking(what)
  }

  const problem = restoring.error ?? error
  return (
    <>
      <DialogHeader className={dialogLayout.header}>
        <DialogTitle>Version history</DialogTitle>
        <DialogDescription className="break-words">
          <ItemName name={item?.name ?? file.name} />
        </DialogDescription>
      </DialogHeader>
      <div className={`${dialogLayout.body} pb-6`}>
        {item ? (
          <ul className="divide-y rounded-2xl bg-muted/60 pr-2 pl-4">
            {item.versions.map((v) => (
              <VersionRow
                key={v.id}
                version={v}
                disabled={restoring.loading}
                onRestore={
                  canEdit && !v.isCurrent ? () => restore(v) : undefined
                }
                onRename={canEdit ? () => ask("rename", v) : undefined}
                onDelete={
                  canDelete && !v.isCurrent ? () => ask("delete", v) : undefined
                }
              />
            ))}
          </ul>
        ) : loading ? (
          <div className="flex justify-center py-10">
            <Spinner className="size-6 text-muted-foreground" />
          </div>
        ) : (
          !error && (
            <p className="text-muted-foreground">This file no longer exists.</p>
          )
        )}
        {problem && (
          <p className="font-medium text-destructive">
            {errorMessage(problem)}
          </p>
        )}
      </div>

      <NamePromptModal
        isOpen={asking === "rename"}
        onClose={() => setAsking(null)}
        onSubmit={async (name) => {
          await renameVersion({
            variables: { fileId: file.id, versionId: chosen!.id, name },
          })
        }}
        title="Rename version"
        fieldLabel="Version name"
        initialValue={chosen?.name ?? ""}
        allowEmpty
      />
      <ConfirmModal
        isOpen={asking === "delete"}
        onClose={() => setAsking(null)}
        onConfirm={async () => {
          await deleteVersion({
            variables: { fileId: file.id, versionId: chosen!.id },
          })
          await refetch()
        }}
        title="Delete this version?"
        description={
          chosen &&
          `"${titleOf(chosen)}" is deleted for good. The file and its other versions stay.`
        }
        confirmLabel="Delete"
        destructive
      />
    </>
  )
}

function VersionRow({
  version,
  disabled,
  onRestore,
  onRename,
  onDelete,
}: {
  version: Version
  disabled: boolean
  onRestore?: () => void
  onRename?: () => void
  onDelete?: () => void
}) {
  const title = titleOf(version)
  const size = formatBytes(Number(version.size))
  return (
    <li className="flex min-h-14 items-center gap-2 py-2">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <span className="truncate font-medium" title={title}>
            {title}
          </span>
          {version.isCurrent && <Badge variant="secondary">Current</Badge>}
        </div>
        <p className="text-xs text-muted-foreground">
          {version.name
            ? `${formatDateTime(version.createdAt)} · ${size}`
            : size}
        </p>
        {version.replacedUnseen && (
          <p className="flex items-center gap-1 text-xs text-amber-700 dark:text-amber-400">
            <TriangleAlert className="size-3 shrink-0" />
            The next save didn't include these changes
          </p>
        )}
      </div>
      {(onRestore || onRename || onDelete) && (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                variant="ghost"
                size="icon"
                disabled={disabled}
                aria-label={`Options for ${title}`}
              />
            }
          >
            <MoreHorizontal />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-40">
            {onRestore && (
              <DropdownMenuItem onClick={onRestore}>
                <RotateCcw />
                Restore
              </DropdownMenuItem>
            )}
            {onRename && (
              <DropdownMenuItem onClick={onRename}>
                <Pencil />
                Rename
              </DropdownMenuItem>
            )}
            {onDelete && (
              <DropdownMenuItem variant="destructive" onClick={onDelete}>
                <Trash2 />
                Delete
              </DropdownMenuItem>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </li>
  )
}
