import * as React from "react"
import { useNavigate } from "react-router-dom"
import { SearchIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog"
import { useHost } from "@/universal/host"
import { cn } from "@/lib/utils"
import { isMac } from "@/lib/platform"
import { FilePreviewDialog } from "@/pages/folder/FilePreviewDialog"
import { SearchWindow, type FoundItem } from "./SearchWindow"
import type { AppCommand } from "./useCommands"

/** Opens the search, and so does Cmd+K, or Ctrl+K where there is no Cmd. */
export function SearchButton({ isRow = false }: {
  /** A row on top of the sidebar, as tall as the header of the desktop app next to it. */
  isRow?: boolean
}) {
  const navigate = useNavigate()
  const { isApp } = useHost()
  const input = React.useRef<HTMLInputElement>(null)
  const [open, setOpen] = React.useState(false)
  const [previewFileId, setPreviewFileId] = React.useState<string | null>(null)

  React.useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== "k" || e.shiftKey || e.altKey) return
      if (isMac ? !e.metaKey || e.ctrlKey : !e.ctrlKey || e.metaKey) return
      e.preventDefault()
      // Not on top of another window.
      if (open || !document.querySelector('[role="dialog"]')) setOpen(!open)
    }
    window.addEventListener("keydown", onKeyDown)
    return () => window.removeEventListener("keydown", onKeyDown)
  }, [open])

  const visit = (path: string, newTab: boolean) => {
    if (newTab && !isApp) {
      window.open(path, "_blank", "noopener")
      return
    }
    setOpen(false)
    navigate(path)
  }
  const openItem = (item: FoundItem, newTab: boolean) => {
    if (item.type === "FOLDER") visit(`/folder/${item.id}`, newTab)
    else if (newTab && !isApp) visit(`/file/${item.id}`, true)
    else {
      setOpen(false)
      setPreviewFileId(item.id)
    }
  }
  const run = (command: AppCommand, newTab: boolean) => {
    if ("path" in command) {
      visit(command.path, newTab)
      return
    }
    setOpen(false)
    command.run()
  }

  return (
    <>
      <Button
        variant="outline"
        size="sm"
        aria-label="Search"
        onClick={() => setOpen(true)}
        className={cn(
          "text-muted-foreground",
          isRow
            ? "mb-1 h-12 w-full justify-start gap-2 rounded-none border-0 border-b border-sidebar-border bg-transparent px-4 hover:bg-sidebar-accent focus-visible:ring-inset active:not-aria-[haspopup]:translate-y-0 dark:bg-transparent"
            : "sm:w-52 sm:justify-start"
        )}
      >
        <SearchIcon />
        <span className={cn(!isRow && "hidden sm:inline")}>Search</span>
        <kbd className={cn("ml-auto font-sans text-xs opacity-70", !isRow && "hidden sm:inline")}>
          {isMac ? "⌘K" : "Ctrl K"}
        </kbd>
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          initialFocus={input}
          showCloseButton={false}
          className="top-[10dvh] translate-y-0 gap-0 overflow-hidden p-0 sm:max-w-2xl"
        >
          <DialogTitle className="sr-only">Search</DialogTitle>
          <SearchWindow input={input} onOpen={openItem} onRun={run} />
        </DialogContent>
      </Dialog>
      <FilePreviewDialog
        fileId={previewFileId}
        onClose={() => setPreviewFileId(null)}
      />
    </>
  )
}
