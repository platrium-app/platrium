import * as React from "react"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"

/** The page of a list after the last one that was read. */
export interface Next {
  cursor: string
  load: () => Promise<unknown>
}

/**
 * The end of a list that is read in pages. Reads the next one just before it is scrolled to.
 * Needs the cursor as its key.
 */
export function NextPage({ load }: Pick<Next, "load">) {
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
    <div className="relative flex justify-center py-3">
      {/* Reaches up into the list, so that a page is there before its place is seen. */}
      <div
        ref={end}
        className="pointer-events-none absolute bottom-0 h-150 w-px"
      />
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
