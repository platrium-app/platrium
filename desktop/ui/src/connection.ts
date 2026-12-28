import { useSyncExternalStore } from "react"

const CHECK_EVERY = 5000

let isAway = false
let timer: number | undefined
const listeners = new Set<() => void>()

/** Asks whether the server can be reached, and again until it can. */
export async function checkConnection() {
  clearTimeout(timer)
  const answer = await fetch("/api/auth/clients").catch(() => null)
  const now = !answer || answer.status === 502
  clearTimeout(timer)
  if (now) timer = window.setTimeout(checkConnection, CHECK_EVERY)
  if (now === isAway) return
  isAway = now
  listeners.forEach((changed) => changed())
}

window.addEventListener("offline", () => void checkConnection())

function subscribe(changed: () => void) {
  listeners.add(changed)
  return () => void listeners.delete(changed)
}

/** The agent only notices this when it asks for changes, which can take minutes. */
export const useIsAway = () => useSyncExternalStore(subscribe, () => isAway)
