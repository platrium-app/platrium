import { useSyncExternalStore } from "react"

const KEY = "open files"
const CHANGED = "open-files-changed"

/** What a double click on a file does. */
export const WAYS = [
  { value: "preview", label: "Show the preview", text: "Files without one have a button that opens them in an app." },
  { value: "app-without-preview", label: "Show the preview, or open the app if there is none", text: "Also for files that are too large to preview." },
  { value: "app", label: "Always open the app", text: "The program that this computer has for the type of file." },
] as const

export type Way = (typeof WAYS)[number]["value"]

const read = () => WAYS.find(({ value }) => value === localStorage.getItem(KEY))?.value ?? "preview"

export function setWay(way: Way) {
  localStorage.setItem(KEY, way)
  window.dispatchEvent(new Event(CHANGED))
}

function subscribe(changed: () => void) {
  window.addEventListener(CHANGED, changed)
  return () => window.removeEventListener(CHANGED, changed)
}

export const useWay = () => useSyncExternalStore(subscribe, read)
