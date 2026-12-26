import { useState } from "react"
import { useQuery } from "@apollo/client/react"
import { CircleAlertIcon, HardDrive, Search, ShieldCheck, SlidersHorizontal } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { limitText } from "@/components/storage/limit"
import { Button } from "@/components/ui/button"
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { useSetBreadcrumbs } from "@/contexts/BreadcrumbContext"
import type { DriveType } from "@/graphql/graphql"
import { useDebouncedValue } from "@/hooks/useDebouncedValue"
import { formatBytes } from "@/lib/format"
import { DrivesTable } from "./DrivesTable"
import { DefaultLimitsDialog, DriveLimitDialog } from "./StorageDialogs"
import { ADMIN_DRIVES, STORAGE_SETTINGS, type AdminDriveNode } from "./storageQueries"

const PAGE_SIZE = 50

const TYPES = { ALL: "All drives", PRIVATE: "Private drives", SHARED: "Shared drives" }

/** What the organization's drives hold, and how much they may. */
export default function AdminStorageView() {
  useSetBreadcrumbs([
    { label: "Admin console", icon: ShieldCheck },
    { label: "Storage Quota", icon: HardDrive },
  ])

  const [search, setSearch] = useState("")
  const [type, setType] = useState<keyof typeof TYPES>("ALL")
  const [dialog, setDialog] = useState<"defaults" | AdminDriveNode | null>(null)
  const [loadingMore, setLoadingMore] = useState(false)
  const debouncedSearch = useDebouncedValue(search.trim())

  const { data: settingsData } = useQuery(STORAGE_SETTINGS, { fetchPolicy: "cache-and-network" })
  const { data, loading, error, fetchMore } = useQuery(ADMIN_DRIVES, {
    fetchPolicy: "cache-and-network",
    nextFetchPolicy: "cache-first",
    variables: {
      first: PAGE_SIZE,
      search: debouncedSearch || undefined,
      driveType: type === "ALL" ? undefined : (type as DriveType),
    },
  })
  const settings = settingsData?.storageSettings
  const connection = data?.adminDrives
  const drives = connection?.edges.map((e) => e.node) ?? []

  const loadMore = async () => {
    setLoadingMore(true)
    try {
      await fetchMore({ variables: { after: connection?.pageInfo.endCursor } })
    } finally {
      setLoadingMore(false)
    }
  }

  return (
    <div className="flex h-full w-full flex-1 flex-col overflow-hidden">
      {settings && (
        <dl className="grid shrink-0 grid-cols-2 gap-2 px-1 pt-1 pb-3 lg:grid-cols-4">
          <Fact label="In use">
            {formatBytes(Number(settings.totalUsed))}
            {settings.totalQuota != null && ` of ${formatBytes(Number(settings.totalQuota))}`}
          </Fact>
          <Fact label="Each private drive">{limitText(settings.privateDriveQuota)}</Fact>
          <Fact label="Each shared drive">{limitText(settings.sharedDriveQuota)}</Fact>
          <Fact label="Old versions">
            {settings.countVersions ? "Count toward limits" : "Don't count"}
          </Fact>
        </dl>
      )}

      <div className="flex shrink-0 flex-wrap items-center gap-2 px-1 pb-3">
        <InputGroup className="min-w-52 flex-1 sm:max-w-xs">
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search by drive or owner"
            aria-label="Search drives"
          />
        </InputGroup>
        <Select value={type} onValueChange={(v) => v && setType(v)} items={TYPES}>
          <SelectTrigger aria-label="Filter by type">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              {Object.entries(TYPES).map(([value, label]) => (
                <SelectItem key={value} value={value}>
                  {label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        <Button className="ml-auto" onClick={() => setDialog("defaults")} disabled={!settings}>
          <SlidersHorizontal className="size-4" />
          <span>Default limits</span>
        </Button>
      </div>

      {loading && !data ? (
        <div className="flex flex-1 items-center justify-center">
          <Spinner className="size-6 text-muted-foreground" />
        </div>
      ) : error && !data ? (
        <PlaceholderView
          icon={CircleAlertIcon}
          variant="error"
          title="Couldn't load the drives"
          description={error.message}
        />
      ) : drives.length === 0 ? (
        <PlaceholderView
          icon={HardDrive}
          title="No drives match"
          description="Try a different search or show all drives."
        />
      ) : (
        <>
          <DrivesTable drives={drives} onEdit={setDialog} />
          <div className="flex shrink-0 items-center justify-between pt-3 text-sm text-muted-foreground">
            <span>
              Showing {drives.length} of {connection?.totalCount}
            </span>
            {connection?.pageInfo.hasNextPage && (
              <Button variant="outline" size="sm" onClick={loadMore} disabled={loadingMore}>
                {loadingMore && <Spinner className="mr-2 size-4" />}
                Load more
              </Button>
            )}
          </div>
        </>
      )}

      {settings && dialog === "defaults" && (
        <DefaultLimitsDialog settings={settings} onClose={() => setDialog(null)} />
      )}
      {settings && dialog && dialog !== "defaults" && (
        <DriveLimitDialog drive={dialog} settings={settings} onClose={() => setDialog(null)} />
      )}
    </div>
  )
}

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0 rounded-2xl bg-muted/60 px-4 py-3">
      <dt className="truncate text-xs text-muted-foreground">{label}</dt>
      <dd className="truncate text-sm font-medium">{children}</dd>
    </div>
  )
}
