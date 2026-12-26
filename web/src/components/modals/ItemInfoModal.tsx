import { useQuery } from "@apollo/client/react"
import type { ReactNode } from "react"
import { graphql } from "@/graphql"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { ConfidentialityBadge } from "@/components/custom/ConfidentialityBadge"
import { ProcessingText } from "@/components/custom/ProcessingText"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { readStorage } from "@/components/storage/storage"
import { useDrives } from "@/pages/drives/useDrives"
import { errorMessage } from "@/lib/errors"
import { formatBytes, formatDateTime } from "@/lib/format"
import { humanizeRole } from "./share/shareUtils"
import { ItemName } from "@/components/custom/ItemName"

const GET_ITEM_INFO = graphql(`
  query GetItemInfo($id: ID!) {
    item(id: $id) {
      id
      parentId
      name
      type
      myCapabilities
      confidentiality {
        id
        name
        description
        color
      }
      createdAt
      updatedAt
      path {
        id
        name
      }
      ... on File {
        size
        mimeType
        processing
        versions {
          id
          name
          isCurrent
        }
      }
    }
  }
`)

export interface InfoItem {
  id: string
  name: string
  /** The role it was shared with the user as, when that is known. */
  sharedAs?: string
}

/** What the server knows about a file, folder or drive. Closed while `item` is null. */
export function ItemInfoModal({
  item,
  onClose,
}: {
  item: InfoItem | null
  onClose: () => void
}) {
  return (
    <Dialog open={!!item} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className={dialogLayout.content}>
        {item && <ItemInfo item={item} />}
      </DialogContent>
    </Dialog>
  )
}

function ItemInfo({ item }: { item: InfoItem }) {
  const { data, loading, error } = useQuery(GET_ITEM_INFO, {
    variables: { id: item.id },
    fetchPolicy: "cache-and-network",
  })
  const info = data?.item
  const isDrive = !!info && !info.parentId
  const { drives } = useDrives()

  const file = info && "versions" in info ? info : null
  // Only this list has it, not the item.
  const drive = isDrive ? drives.find((d) => d.id === item.id)?.driveMetadata : null
  const storage = drive && readStorage(drive)
  const where = info?.path.filter((p) => p.id !== item.id).map((p) => p.name)
  const versionName = file?.versions.find((v) => v.isCurrent)?.name

  return (
    <>
      <DialogHeader className={dialogLayout.header}>
        <DialogTitle className="pr-8 break-words">
          <ItemName name={info?.name ?? item.name} type={info && !file ? "FOLDER" : "FILE"} />
        </DialogTitle>
        <DialogDescription className="sr-only">
          Details about this item.
        </DialogDescription>
      </DialogHeader>
      <div className={`${dialogLayout.body} pb-6`}>
        {info ? (
          <>
            <Section title="General">
              <Row label="Kind">
                {file ? "File" : isDrive ? "Drive" : "Folder"}
              </Row>
              {file && <Row label="MIME type">{file.mimeType}</Row>}
              {file && <Row label="Size">{sizeText(Number(file.size))}</Row>}
              {file?.processing && (
                <Row label="Status"><ProcessingText item={file} /></Row>
              )}
              {!!where?.length && <Row label="Where">{where.join(" › ")}</Row>}
              {info.confidentiality && (
                <Row label="Confidentiality"><ConfidentialityBadge tag={info.confidentiality} /></Row>
              )}
              {item.sharedAs && <Row label="Shared as">{item.sharedAs}</Row>}
            </Section>
            <Section title="Dates">
              <Row label="Created">{formatDateTime(info.createdAt)}</Row>
              <Row label="Modified">{formatDateTime(info.updatedAt)}</Row>
            </Section>
            {file && (
              <Section title="Versions">
                <Row label="Saved versions">
                  {file.versions.length.toLocaleString()}
                </Row>
                {versionName && (
                  <Row label="Current version">{versionName}</Row>
                )}
              </Section>
            )}
            {drive && storage && (
              <Section title="Storage">
                <Row label="Drive type">
                  {drive.driveType === "SHARED"
                    ? "Shared drive"
                    : "Private drive"}
                </Row>
                <Row label="Files, with the trash">{formatBytes(storage.files)}</Row>
                <Row label="Old versions">{formatBytes(storage.versions)}</Row>
                <Row label="Limit">
                  {storage.limit === null ? (
                    "None"
                  ) : (
                    <>
                      {formatBytes(storage.limit)}, {storage.percent}% used
                      {storage.versions > 0 && !drive.countsVersions && (
                        <div className="text-xs">Old versions don't count.</div>
                      )}
                    </>
                  )}
                </Row>
              </Section>
            )}
            {info.myCapabilities.length > 0 && (
              <Section title="You can">
                <Row>{info.myCapabilities.map(humanizeRole).join(", ")}</Row>
              </Section>
            )}
          </>
        ) : loading ? (
          <div className="flex justify-center py-10">
            <Spinner className="size-6 text-muted-foreground" />
          </div>
        ) : (
          !error && (
            <p className="text-muted-foreground">This item no longer exists.</p>
          )
        )}
        {error && (
          <p className="font-medium text-destructive">{errorMessage(error)}</p>
        )}
      </div>
    </>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h3 className="mb-1.5 text-xs font-medium text-muted-foreground">
        {title}
      </h3>
      <dl className="divide-y rounded-2xl bg-muted/60 px-4">{children}</dl>
    </section>
  )
}

function Row({ label, children }: { label?: string; children: ReactNode }) {
  return (
    <div className="flex justify-between gap-6 py-2.5">
      {label && <dt className="shrink-0">{label}</dt>}
      <dd
        className={`min-w-0 break-words text-muted-foreground ${label ? "text-right" : ""}`}
      >
        {children}
      </dd>
    </div>
  )
}

/** "1.2 MB (1,234,567 bytes)"; small files need no second number. */
function sizeText(bytes: number): string {
  const short = formatBytes(bytes)
  return bytes < 1024 ? short : `${short} (${bytes.toLocaleString()} bytes)`
}
