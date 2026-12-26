import * as React from "react"
import { useQuery } from "@apollo/client/react"
import { useMatch } from "react-router-dom"
import { SearchX, TextSearch, type LucideIcon } from "lucide-react"

import {
  ConfidentialityBadge,
  type Tag,
} from "@/components/custom/ConfidentialityBadge"
import { ItemIcon } from "@/components/custom/ItemIcon"
import { Button } from "@/components/ui/button"
import {
  Command,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command"
import { Spinner } from "@/components/ui/spinner"
import { useBreadcrumbs } from "@/contexts/BreadcrumbContext"
import type { ItemColor, SearchQuery } from "@/graphql/graphql"
import { useDebouncedValue } from "@/hooks/useDebouncedValue"
import { errorMessage } from "@/lib/errors"
import { formatAgo, formatDateTime } from "@/lib/format"
import { isMac } from "@/lib/platform"
import { cn } from "@/lib/utils"
import { useDrives } from "@/pages/drives/useDrives"
import { RECENT_FILES } from "@/pages/recent/recentQueries"
import { SearchFilterBar } from "./SearchFilterBar"
import { PLACES, toSearchFilter, type Filters } from "./searchFilters"
import { SEARCH } from "./searchQueries"
import { findCommands, useCommands, type AppCommand } from "./useCommands"
import { ItemName } from "@/components/custom/ItemName"

const PAGE_SIZE = 20
const DEBOUNCE_MS = 200
const RECENT = 5
/** How many commands are above the files at most. */
const COMMANDS = 6
/** The value of the row that searches inside names. */
const DEEPER = "deeper"

export interface FoundItem {
  id: string
  name: string
  type: string
  updatedAt: unknown
  mimeType?: string | null
  color?: ItemColor | null
  confidentiality?: Tag | null
}

/** Finds files and folders, and the pages and commands of the app. What was typed and chosen is gone when it unmounts. */
export function SearchWindow({
  input,
  onOpen,
  onRun,
}: {
  input: React.RefObject<HTMLInputElement | null>
  onOpen: (item: FoundItem, newTab: boolean) => void
  onRun: (command: AppCommand, newTab: boolean) => void
}) {
  const folderId = useMatch("/folder/:id")?.params.id
  const drive = useCurrentDrive(folderId)

  const [typed, setTyped] = React.useState("")
  const [filters, setFilters] = React.useState<Filters>({})
  // The text that was asked for again to look inside names too.
  const [deeper, setDeeper] = React.useState<string>()
  const text = typed.trim()
  const debounced = useDebouncedValue(text, DEBOUNCE_MS)
  const filter = toSearchFilter(filters)
  const searching = Boolean((text && debounced) || filter)

  const { data, loading, error, fetchMore, refetch } = useQuery(SEARCH, {
    variables: {
      text: debounced,
      filter,
      currentFolderId: folderId,
      typing: deeper !== debounced,
      first: PAGE_SIZE,
    },
    skip: !searching,
    fetchPolicy: "cache-and-network",
  })
  const recent = useQuery(RECENT_FILES, {
    variables: { first: 8 },
    fetchPolicy: "cache-and-network",
  })

  // The results on screen stay until there are new ones.
  const [shown, setShown] = React.useState<{
    text: string
    search: SearchQuery["search"]
  }>()
  if (!searching && shown) setShown(undefined)
  if (searching && data && data.search !== shown?.search)
    setShown({ text: debounced, search: data.search })

  const hits = shown?.search.edges.map((e) => e.node)
  const files = recent.data?.recentFiles.edges
    .slice(0, RECENT)
    .map((e) => e.node)
  // The filters are about files.
  const allCommands = useCommands()
  const commands = filter
    ? []
    : text
      ? findCommands(allCommands, text).slice(0, COMMANDS)
      : allCommands
  const groups = [...new Set(commands.map((c) => c.group))]
  const outdated = text !== debounced || (searching && !data)
  const failed = searching && !data && !loading ? error : undefined

  const place =
    PLACES.find((p) => p.value === filters.place)?.label ??
    drive?.name ??
    (folderId ? "this drive" : "My Drive")

  const nameStart = shown?.search.narrowed === "NAME_START"
  const searchDeeper = () => setDeeper(shown?.text)

  // A new search starts at its first result, and more results change nothing.
  const [selected, setSelected] = React.useState("")
  const first =
    (text && commands[0]?.id) ||
    (hits
      ? (hits[0]?.item.id ?? DEEPER)
      : (files?.[0]?.file.id ?? commands[0]?.id ?? ""))
  const [lastFirst, setLastFirst] = React.useState(first)
  if (first !== lastFirst) {
    setLastFirst(first)
    setSelected(first)
  }

  const newTab = React.useRef(false)
  const noteKeys = (e: React.KeyboardEvent | React.MouseEvent) => {
    newTab.current = e.metaKey || e.ctrlKey
  }
  const open = (item: FoundItem) => onOpen(item, newTab.current)
  const run = (command: AppCommand) => onRun(command, newTab.current)

  return (
    <Command
      label="Search"
      className="p-0"
      shouldFilter={false}
      vimBindings={false}
      value={selected}
      onValueChange={setSelected}
      onClickCapture={noteKeys}
      onKeyDownCapture={noteKeys}
      onKeyDown={(e) => {
        // Enter must not open a result of what was typed before.
        const isCommand = commands.some((c) => c.id === selected)
        if (e.key === "Enter" && outdated && !isCommand) e.preventDefault()
      }}
    >
      {/* The search box is the head of the window, so it has no box of its own. */}
      <div className="relative border-b p-2 **:data-[slot=input-group]:h-11 **:data-[slot=input-group]:bg-transparent">
        <CommandInput
          ref={input}
          value={typed}
          onValueChange={setTyped}
          placeholder="Search files, pages and settings"
          className="pr-9 text-base"
        />
        {(loading || text !== debounced) && (
          <Spinner className="absolute top-6.5 right-6 size-4 text-muted-foreground" />
        )}
      </div>
      <SearchFilterBar
        filters={filters}
        onChange={setFilters}
        drive={drive?.driveMetadata?.driveType === "SHARED" ? drive : undefined}
        input={input}
      />
      <CommandList
        key={shown ? `${shown.text} ${JSON.stringify(filter)}` : "recent"}
        className="h-[min(26rem,50dvh)] max-h-none p-1 pt-0 *:[[cmdk-list-sizer]]:flex *:[[cmdk-list-sizer]]:min-h-full *:[[cmdk-list-sizer]]:flex-col"
      >
        {text && commands.length > 0 && (
          <CommandGroup heading="Go to">
            {commands.map((command) => (
              <CommandRow
                key={command.id}
                command={command}
                text={text}
                onRun={run}
              />
            ))}
          </CommandGroup>
        )}
        {failed ? (
          <Note icon={SearchX} title={errorMessage(failed)}>
            <Button
              variant="outline"
              size="sm"
              onClick={() => void refetch().catch(() => {})}
            >
              Try again
            </Button>
          </Note>
        ) : hits ? (
          <>
            {hits.length > 0 && (
              <CommandGroup heading={commands.length > 0 ? "Files" : undefined}>
                {hits.map(({ item, location }) => (
                  <ItemRow
                    key={item.id}
                    item={item}
                    text={shown?.text}
                    note={
                      location.map((f) => f.name).join(" / ") ||
                      "Shared with me"
                    }
                    onOpen={open}
                  />
                ))}
              </CommandGroup>
            )}
            {shown?.search.pageInfo.hasNextPage && !outdated && (
              <More
                key={shown.search.pageInfo.endCursor}
                load={() =>
                  fetchMore({
                    variables: { after: shown.search.pageInfo.endCursor },
                  })
                }
              />
            )}
            {hits.length === 0 && commands.length === 0 && (
              <Note
                icon={SearchX}
                title={
                  nameStart
                    ? `No names start with “${shown?.text}”`
                    : "Nothing found"
                }
              >
                {nameStart && (
                  <DeeperItem place={place} onSelect={searchDeeper} centered />
                )}
              </Note>
            )}
            {hits.length + commands.length > 0 && nameStart && (
              <CommandGroup>
                <DeeperItem place={place} onSelect={searchDeeper} />
              </CommandGroup>
            )}
            {shown?.search.narrowed === "CURRENT_DRIVE" && (
              <p className="px-5 pt-1 pb-3 text-xs text-muted-foreground">
                Only from {place}. Type three letters or more to search
                everywhere.
              </p>
            )}
          </>
        ) : text ? null : (
          <>
            {!!files?.length && (
              <CommandGroup heading="Recent">
                {files.map(({ file, edited, at }) => (
                  <ItemRow
                    key={file.id}
                    item={file}
                    note={`You ${edited ? "edited" : "opened"} it ${formatAgo(at)}`}
                    onOpen={open}
                  />
                ))}
              </CommandGroup>
            )}
            {groups.map((group) => (
              <CommandGroup key={group} heading={group}>
                {commands
                  .filter((c) => c.group === group)
                  .map((command) => (
                    <CommandRow
                      key={command.id}
                      command={command}
                      onRun={run}
                    />
                  ))}
              </CommandGroup>
            ))}
          </>
        )}
      </CommandList>
      <div className="hidden items-center gap-4 border-t px-5 py-2.5 text-xs text-muted-foreground sm:flex">
        <Key keys="↑↓">Move</Key>
        <Key keys="↵">Open</Key>
        <Key keys={isMac ? "⌘↵" : "Ctrl ↵"}>New tab</Key>
        <span className="ml-auto">
          <Key keys="Esc">Close</Key>
        </span>
      </div>
    </Command>
  )
}

/** The drive that is open, unless only a part of it is shared with the user. */
function useCurrentDrive(folderId?: string) {
  const { breadcrumbs } = useBreadcrumbs()
  const { drives } = useDrives()
  return folderId ? drives.find((d) => d.id === breadcrumbs[0]?.id) : undefined
}

function ItemRow({
  item,
  text,
  note,
  onOpen,
}: {
  item: FoundItem
  /** What was searched for. */
  text?: string
  note: string
  onOpen: (item: FoundItem) => void
}) {
  return (
    <CommandItem
      value={item.id}
      onSelect={() => onOpen(item)}
      className="gap-3 [&>svg:last-child]:hidden"
    >
      <span>
        <ItemIcon
          type={item.type}
          mimeType={item.mimeType}
          color={item.color}
        />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate">
          <ItemName name={item.name} type={item.type} match={text} />
        </span>
        <span className="block truncate text-xs font-normal text-muted-foreground">
          {note}
        </span>
      </span>
      <ConfidentialityBadge tag={item.confidentiality} />
      {text !== undefined && (
        <span
          title={formatDateTime(item.updatedAt)}
          className="hidden shrink-0 text-xs font-normal text-muted-foreground sm:block"
        >
          {new Date(item.updatedAt as string).toLocaleDateString(undefined, {
            dateStyle: "medium",
          })}
        </span>
      )}
    </CommandItem>
  )
}

function CommandRow({
  command,
  text,
  onRun,
}: {
  command: AppCommand
  /** What was searched for. */
  text?: string
  onRun: (command: AppCommand) => void
}) {
  return (
    <CommandItem
      value={command.id}
      onSelect={() => onRun(command)}
      className="gap-3 [&>svg:last-child]:hidden"
    >
      <command.icon className="size-5 text-muted-foreground" />
      <span className="min-w-0 flex-1 truncate">
        {text ? (
          <ItemName name={command.label} type="COMMAND" match={text} />
        ) : (
          command.label
        )}
      </span>
      {text && (
        <span className="shrink-0 text-xs font-normal text-muted-foreground">
          {command.group}
        </span>
      )}
    </CommandItem>
  )
}

/** The end of the list. Loads more results once it can be seen. */
function More({ load }: { load: () => Promise<unknown> }) {
  const end = React.useRef<HTMLDivElement>(null)
  const [failed, setFailed] = React.useState(false)
  const run = React.useEffectEvent(() => {
    load().catch(() => setFailed(true))
  })
  React.useEffect(() => {
    if (failed || !end.current) return
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) return
      observer.disconnect()
      run()
    })
    observer.observe(end.current)
    return () => observer.disconnect()
  }, [failed])

  return (
    <div ref={end} className="flex justify-center py-3">
      {failed ? (
        <Button variant="outline" size="sm" onClick={() => setFailed(false)}>
          Couldn’t load more. Try again
        </Button>
      ) : (
        <Spinner className="size-4 text-muted-foreground" />
      )}
    </div>
  )
}

/** Asks again, for names that have the text anywhere. */
function DeeperItem({
  place,
  onSelect,
  centered,
}: {
  place: string
  onSelect: () => void
  /** Looks like a button, for when it is the only choice. */
  centered?: boolean
}) {
  return (
    <CommandItem
      value={DEEPER}
      onSelect={onSelect}
      className={cn(
        "max-w-full gap-3 [&>svg:last-child]:hidden",
        centered && "border px-4 text-foreground"
      )}
    >
      <TextSearch className="size-5 text-muted-foreground" />
      <span className="truncate">Search inside names in {place}</span>
    </CommandItem>
  )
}

/** Fills the empty list. */
function Note({
  icon: Icon,
  title,
  children,
}: {
  icon: LucideIcon
  title: string
  children?: React.ReactNode
}) {
  return (
    <div className="m-auto flex max-w-full flex-col items-center gap-4 p-6 text-center text-sm text-muted-foreground">
      <div className="flex size-12 items-center justify-center rounded-full bg-muted">
        <Icon className="size-5" />
      </div>
      <p className="max-w-full wrap-break-word">{title}</p>
      {children}
    </div>
  )
}

function Key({ keys, children }: { keys: string; children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <kbd className="rounded-md bg-muted px-1.5 py-0.5 font-sans">{keys}</kbd>
      {children}
    </span>
  )
}
