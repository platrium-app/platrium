import * as React from "react"
import { useNavigate } from "react-router-dom"
import { SearchIcon } from "lucide-react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog"
import { FilePreviewDialog } from "@/pages/folder/FilePreviewDialog"
import { SearchWindow, type FoundItem } from "./SearchWindow"

const isMac = /Mac|iPhone|iPad/.test(navigator.platform)

/** Opens the search, and so does Cmd+K, or Ctrl+K where there is no Cmd. */
export function SearchButton() {
  const navigate = useNavigate()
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

  const openItem = (item: FoundItem, newTab: boolean) => {
    const path = `/${item.type === "FOLDER" ? "folder" : "file"}/${item.id}`
    if (newTab) {
      window.open(path, "_blank", "noopener")
      return
    }
    setOpen(false)
    if (item.type === "FOLDER") navigate(path)
    else setPreviewFileId(item.id)
  }

  return (
    <>
      <Button
        variant="outline"
        size="sm"
        aria-label="Search"
        onClick={() => setOpen(true)}
        className="text-muted-foreground"
      >
        <SearchIcon />
        <span className="hidden sm:inline">Search</span>
        <kbd className="hidden font-sans text-xs opacity-70 sm:inline">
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
          <SearchWindow input={input} onOpen={openItem} />
        </DialogContent>
      </Dialog>
      <FilePreviewDialog
        fileId={previewFileId}
        onClose={() => setPreviewFileId(null)}
      />
    </>
  )
}
