import type { MouseEvent, ReactNode } from "react"
import { X } from "lucide-react"
import { Button } from "web"
import { closeWindow, dragWindow } from "./native"

/** The top of the window, which has no title bar of the system. It moves the window and closes it. */
export function TopBar({ className, children }: { className?: string; children?: ReactNode }) {
  const drag = (e: MouseEvent) => {
    const at = e.target as Element
    // Menus and dialogs of the bar are somewhere else on the page.
    if (e.button === 0 && e.currentTarget.contains(at) && !at.closest("button")) void dragWindow()
  }
  return (
    <header onMouseDown={drag} className={`flex cursor-default items-center gap-2.5 py-3 pr-2 pl-4 ${className ?? ""}`}>
      {children}
      <Button variant="ghost" size="icon-sm" className="ml-auto text-muted-foreground" aria-label="Close" onClick={() => void closeWindow()}>
        <X />
      </Button>
    </header>
  )
}
