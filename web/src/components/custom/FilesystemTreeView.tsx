import * as React from "react"
import { useVirtualizer } from "@tanstack/react-virtual"
import { ChevronDown, ChevronRight, Folder } from "lucide-react"
import { useApolloClient } from "@apollo/client/react"
import { graphql } from "@/graphql"
import { SidebarMenuItem, SidebarMenuButton } from "@/components/ui/sidebar"
import { NextPage } from "./NextPage"

export interface FileTreeNode {
  id: string
  name: string
  icon?: React.ElementType
  /** Shown at the end of its row. */
  detail?: React.ReactNode
  /** What is in it. Without this it is a folder, whose folders are read once it is expanded. */
  children?: FileTreeNode[]
}

const GET_SUBFOLDERS = graphql(`
  query GetSubfolders($folderId: ID!, $after: String) {
    folderContents(
      folderId: $folderId
      type: FOLDER
      sort: { field: NAME }
      first: 100
      after: $after
    ) {
      pageInfo {
        hasNextPage
        endCursor
      }
      edges {
        node {
          id
          name
        }
      }
    }
  }
`)

/** The folders in a folder, as far as they were read. */
interface Subfolders {
  nodes: FileTreeNode[]
  /** Where the next page starts. Null if there is none. */
  next: string | null
}

type Row =
  | { key: string; level: number; node: FileTreeNode }
  | { key: string; level: number; parentId: string; after?: string }

/** A row, with the gap to the next one. */
const ROW_HEIGHT = 38

/** Folders that expand to the ones in them. Only the rows in view are drawn. */
export function FilesystemTree({
  nodes,
  activeId,
  onSelect,
  expanded: initiallyExpanded = [],
  className,
}: {
  nodes: FileTreeNode[]
  activeId?: string
  onSelect?: (nodeId: string) => void
  /** The IDs of nodes that start expanded. */
  expanded?: string[]
  className?: string
}) {
  const client = useApolloClient()
  const [expanded, setExpanded] = React.useState<ReadonlySet<string>>(
    () => new Set(initiallyExpanded)
  )
  const [read, setRead] = React.useState<ReadonlyMap<string, Subfolders>>(
    new Map()
  )

  const load = async (folderId: string, after?: string) => {
    // The cache has all pages of a list as one, and this needs each by itself.
    const { data } = await client.query({
      query: GET_SUBFOLDERS,
      variables: { folderId, after },
      fetchPolicy: "no-cache",
    })
    if (!data) return
    const { edges, pageInfo } = data.folderContents
    setRead((prev) => {
      const before = after ? (prev.get(folderId)?.nodes ?? []) : []
      const known = new Set(before.map((n) => n.id))
      return new Map(prev).set(folderId, {
        nodes: [
          ...before,
          ...edges.map((e) => e.node).filter((n) => !known.has(n.id)),
        ],
        next: pageInfo.hasNextPage ? pageInfo.endCursor : null,
      })
    })
  }

  const toggle = (id: string) =>
    setExpanded((prev) => {
      const next = new Set(prev)
      if (!next.delete(id)) next.add(id)
      return next
    })

  const rows = React.useMemo(() => {
    const out: Row[] = []
    const add = (nodes: FileTreeNode[], level: number) => {
      for (const node of nodes) {
        out.push({ key: node.id, level, node })
        if (!expanded.has(node.id)) continue
        const inside = node.children
          ? { nodes: node.children, next: null }
          : read.get(node.id)
        if (inside) add(inside.nodes, level + 1)
        if (!inside || inside.next) {
          const after = inside?.next ?? undefined
          out.push({
            key: `${node.id} ${after}`,
            level: level + 1,
            parentId: node.id,
            after,
          })
        }
      }
    }
    add(nodes, 0)
    return out
  }, [nodes, expanded, read])

  const scroller = React.useRef<HTMLDivElement>(null)
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroller.current,
    getItemKey: (index) => rows[index].key,
    estimateSize: () => ROW_HEIGHT,
    overscan: 10,
  })

  return (
    <div ref={scroller} className={className}>
      <ul
        className="group/tree relative w-full"
        style={{ height: virtualizer.getTotalSize() }}
      >
        {virtualizer.getVirtualItems().map(({ key, index, start }) => {
          const row = rows[index]
          return (
            <SidebarMenuItem
              key={key}
              className="absolute top-0 left-0 w-full"
              style={{
                height: ROW_HEIGHT,
                transform: `translateY(${start}px)`,
              }}
            >
              {Array.from({ length: row.level }, (_, level) => (
                <div
                  key={level}
                  className="pointer-events-none absolute inset-y-0 z-10 w-px bg-sidebar-border opacity-0 transition-opacity duration-200 group-hover/tree:opacity-100"
                  style={{ left: level * 12 + 16 }}
                />
              ))}
              {"node" in row ? (
                <TreeRow
                  node={row.node}
                  level={row.level}
                  active={activeId === row.node.id}
                  expanded={expanded.has(row.node.id)}
                  onToggle={() => toggle(row.node.id)}
                  onSelect={() => onSelect?.(row.node.id)}
                />
              ) : (
                <NextPage load={() => load(row.parentId, row.after)} />
              )}
            </SidebarMenuItem>
          )
        })}
      </ul>
    </div>
  )
}

function TreeRow({
  node,
  level,
  active,
  expanded,
  onToggle,
  onSelect,
}: {
  node: FileTreeNode
  level: number
  active: boolean
  expanded: boolean
  onToggle: () => void
  onSelect: () => void
}) {
  const NodeIcon = node.icon || Folder
  const Chevron = expanded ? ChevronDown : ChevronRight
  return (
    <SidebarMenuButton
      isActive={active}
      onClick={onSelect}
      style={{ paddingLeft: `${level * 12 + 8}px` }}
    >
      <span
        role="button"
        aria-label={`${expanded ? "Collapse" : "Expand"} ${node.name}`}
        className="flex-shrink-0 cursor-pointer"
        onClick={(e) => {
          e.stopPropagation()
          onToggle()
        }}
      >
        <Chevron className="size-4" />
      </span>
      <NodeIcon className="size-4 flex-shrink-0" />
      <span className="min-w-0 flex-1 truncate">{node.name}</span>
      {node.detail}
    </SidebarMenuButton>
  )
}
