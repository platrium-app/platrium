import { invoke } from "@tauri-apps/api/core"

// What the Rust part in src-tauri/ can do for the page. An error is a text for the user.

export interface Account {
  key: string
  /** Such as https://files.example.org */
  server: string
  email: string
}

export interface AccountStatus {
  key: string
  problem: "signed-out" | "unreachable" | null
  /** How many changes the server doesn't have yet. */
  waiting: number
  /** Some of them. Those that the server refused come first and say why. */
  unsent: { path: string; problem: string | null }[]
}

export interface Agent {
  /** Whether files can be shown on this system. */
  exists: boolean
  /** Null if it isn't running. */
  status: { accounts: AccountStatus[] } | null
}

export const accounts = () => invoke<Account[]>("accounts")
export const checkServer = (typed: string) =>
  invoke<{ server: string; is_open_to_others: boolean }>("check_server", { typed })
/** Null if it was canceled. */
export const signIn = (server: string) => invoke<Account | null>("sign_in", { server })
export const cancelSignIn = () => invoke("cancel_sign_in")
/** Returns what went wrong on the server. The account is gone from here in any case. */
export const signOut = (key: string) => invoke<string | null>("sign_out", { key })
/** Returns the status and the text of the answer. */
export const request = (key: string, method: string, path: string, body?: string) =>
  invoke<[number, string]>("request", { key, method, path, body })
export const openWeb = (key: string, path: string) => invoke("open_web", { key, path })
export const openFolder = (key: string) => invoke("open_folder", { key })
export const agent = () => invoke<Agent>("status")
/** Moves the window with the mouse, until the button is up. */
export const dragWindow = () => invoke("drag_window")
/** It stays in the tray. */
export const closeWindow = () => invoke("close_window")
export const startAgent = () => invoke("start_agent")
