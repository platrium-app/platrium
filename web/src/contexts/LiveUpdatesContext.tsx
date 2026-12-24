import * as React from "react"
import { LiveUpdates, type Changes } from "@/lib/liveUpdates"
import { useAuth } from "./AuthContext"

const LiveUpdatesContext = React.createContext<LiveUpdates | null>(null)

/** Listens for changes for as long as somebody is signed in. */
export function LiveUpdatesProvider({ children }: { children: React.ReactNode }) {
  const userId = useAuth().user?.user_id
  const live = React.useMemo(() => (userId ? new LiveUpdates() : null), [userId])
  React.useEffect(() => {
    live?.start()
    return () => live?.stop()
  }, [live])
  return <LiveUpdatesContext.Provider value={live}>{children}</LiveUpdatesContext.Provider>
}

/** Calls back when something changed that the user can see, whoever did it. */
// eslint-disable-next-line react-refresh/only-export-components
export function useLiveUpdates(onChange: (changes: Changes) => void) {
  const live = React.useContext(LiveUpdatesContext)
  const latest = React.useRef(onChange)
  React.useEffect(() => {
    latest.current = onChange
  })
  React.useEffect(() => live?.listen((changes) => latest.current(changes)), [live])
}
