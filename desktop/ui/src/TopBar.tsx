import { useRef, type MouseEvent, type ReactNode } from "react"
import { X } from "lucide-react"
import { Button } from "web"
import { closeWindow, dragWindow } from "./native"

/** The top of the window, which has no title bar of the system. It moves the window and closes it. */
export function TopBar({ className, children }: { className?: string; children?: ReactNode }) {
  const pressed = useRef(false)
  const press = (e: MouseEvent) => {
    const at = e.target as Element
    // Menus and dialogs of the bar are somewhere else on the page.
    pressed.current = e.button === 0 && e.currentTarget.contains(at) && !at.closest("button")
  }
  // Only once the mouse moves: after a mere click, the window would stick to it.
  const move = (e: MouseEvent) => {
    if (!pressed.current || e.buttons !== 1) return
    pressed.current = false
    void dragWindow()
  }
  return (
    <header
      onMouseDown={press}
      onMouseMove={move}
      className={`flex cursor-default items-center gap-2.5 py-3 pr-2 pl-4 ${className ?? ""}`}
    >
      {children}
      <Button variant="ghost" size="icon-sm" className="ml-auto text-muted-foreground" aria-label="Close" onClick={() => void closeWindow()}>
        <X />
      </Button>
    </header>
  )
}
