import { Channel, invoke } from "@tauri-apps/api/core"
import type { Transfer } from "web"

// What the Rust part in src-tauri/ can do for the page. An error is a text for the user.

export interface Account {
  key: string
  /** Such as https://files.example.org */
  server: string
  email: string
  user_id: string
}

export interface AccountStatus {
  key: string
  problem: "signed-out" | "unreachable" | null
  /** How many changes the server doesn't have yet. */
  waiting: number
  /** Some of them. Those that the server refused come first and say why. */
  unsent: { path: string; problem: string | null }[]
  /** How many files are still to be downloaded, of those to keep on this computer. */
  missing: number
  /** Why they can't be. */
  missing_because: string | null
}

export interface Agent {
  /** Whether files can be shown on this system. */
  exists: boolean
  /** Null if it isn't running. */
  status: { accounts: AccountStatus[] } | null
  /** The items to keep on this computer. */
  kept: string[]
}

export interface About {
  version: string
  system: string
}

export const setTitle = (title: string) => invoke("set_title", { title })
export const about = () => invoke<About>("about")
export const accounts = () => invoke<Account[]>("accounts")
export const checkServer = (typed: string) =>
  invoke<{ server: string; is_open_to_others: boolean }>("check_server", { typed })
/** Null if it was canceled. */
export const signIn = (server: string) => invoke<Account | null>("sign_in", { server })
export const cancelSignIn = () => invoke("cancel_sign_in")
/** Returns what went wrong on the server. The account is gone from here in any case. */
export const signOut = (key: string) => invoke<string | null>("sign_out", { key })
/** From now on, the page shows the files of this account. */
export const choose = (key: string) => invoke("choose", { key })
export const openWeb = (key: string, path: string) => invoke("open_web", { key, path })
export const openFolder = () => invoke("open_folder")
/** Opens a file in the program for its type or one that the user chooses, or shows where it is. `folders` are those it is in, from the drive on. */
export const openItem = (item: { folders: string[]; id: string; name: string; way: "app" | "choose" | "folder" }) => invoke("open_item", item)
export const keep = (ids: string[], keep: boolean) => invoke("keep", { ids, keep })
/** What was saved of the lists of files. */
export const readLists = () => invoke<string | null>("read_lists")
export const saveLists = (lists: string) => invoke("save_lists", { lists })

export interface UploadOutcome {
  path: string
  status: string
  message: string | null
}

/** Lets the user choose what to upload. */
export const upload = (folder: string, transfer: string, directories: boolean) =>
  invoke<UploadOutcome[]>("upload", { folder, transfer, directories })
export const cancelTransfer = (id: string) => invoke("cancel_transfer", { id })
export const followTransfers = (tell: (event: Transfer) => void) =>
  invoke("follow_transfers", { events: new Channel(tell) })

export type SocketEvent = "open" | { text: string } | { closed: number }

export const socketOpen = (tell: (event: SocketEvent) => void) =>
  invoke<number>("socket_open", { events: new Channel(tell) })
export const socketSend = (id: number, text: string) => invoke("socket_send", { id, text })
export const socketClose = (id: number) => invoke("socket_close", { id })

export const agent = () => invoke<Agent>("status")
export const startAgent = () => invoke("start_agent")
