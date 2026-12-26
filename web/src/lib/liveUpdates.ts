import { graphql } from "@/graphql"
import { client } from "./apollo"

const ROOTS_CHANGED = graphql(`
  subscription RootsChanged($rootIds: [ID!]!) {
    rootsChanged(rootIds: $rootIds)
  }
`)

/** An item that changed, as the change feed tells it. */
export interface Change {
  /** The drive or shared item it is in. */
  rootId: string
  id: string
  /** Absent if the user can't reach the item any more. */
  item?: { parent_id?: string }
  /** Everything in this folder may have changed too. */
  relist: boolean
}

/**
 * What changed, or "anything" if that can't be told. It is empty when a drive changed and
 * none of its items did, as after the trash was purged: only what the drive holds is new.
 */
export type Changes = Change[] | "anything"

type Listener = (changes: Changes) => void

/** What the server follows for one connection at most. */
const MAX_ROOTS = 1000
/** After being away this long, look for drives and shares that are new. */
const ROOTS_MAX_AGE = 60_000
const RETRY_AFTER = 30_000

/**
 * Keeps the pages of this tab up to date.
 *
 * The server only says which drives and shared items changed. What did is read from the
 * change feed, with the token of the last time. After every connect the server names all
 * of them, so nothing that happened without a connection is missed.
 */
export class LiveUpdates {
  private listeners = new Set<Listener>()
  /** How far each root was read. */
  private tokens = new Map<string, string>()
  private subscription?: { unsubscribe(): void }
  private retry?: number
  private stopped = false

  /** What to look at next: some roots, or all of them and whether there are others. */
  private due: Set<string> | "all" = "all"
  private reading = false
  private readAllAt = 0
  /** A root is gone, or its token was too old. */
  private lost = false

  start() {
    this.stopped = false
    this.due = "all"
    document.addEventListener("visibilitychange", this.onVisible)
    void this.read()
  }

  stop() {
    this.stopped = true
    document.removeEventListener("visibilitychange", this.onVisible)
    window.clearTimeout(this.retry)
    this.subscription?.unsubscribe()
    this.subscription = undefined
  }

  /** Calls back with everything that changes from now on. Returns how to end that. */
  listen(listener: Listener): () => void {
    this.listeners.add(listener)
    return () => void this.listeners.delete(listener)
  }

  private onVisible = () => {
    if (document.visibilityState === "visible" && Date.now() - this.readAllAt > ROOTS_MAX_AGE) this.look("all")
  }

  private look(at: string[] | "all") {
    // One request says which of many roots changed.
    if (at === "all" || at.length > 1 || this.due === "all") this.due = "all"
    else at.forEach((id) => (this.due as Set<string>).add(id))
    void this.read()
  }

  private async read() {
    if (this.reading) return
    this.reading = true
    try {
      while (!this.stopped && (this.due === "all" || this.due.size > 0)) {
        const due = this.due
        this.due = new Set()
        try {
          const changes = due === "all" ? await this.readAll() : await this.readRoots([...due])
          if (!this.stopped) this.listeners.forEach((l) => l(changes))
        } catch {
          this.again()
          return
        }
      }
    } finally {
      this.reading = false
    }
  }

  private again() {
    window.clearTimeout(this.retry)
    if (!this.stopped) this.retry = window.setTimeout(() => this.look("all"), RETRY_AFTER)
  }

  /** Reads what changed anywhere, and follows drives and shared items that are new. */
  private async readAll(): Promise<Changes> {
    const { roots } = await get<{ roots: { item: { id: string }; token: string }[] }>("/api/sync/roots")
    const first = this.readAllAt === 0
    this.readAllAt = Date.now()
    const before = this.tokens
    // A root that is known keeps its token until what changed since was read.
    this.tokens = new Map(roots.map(({ item, token }) => [item.id, before.get(item.id) ?? token]))
    const same = !this.lost && before.size === this.tokens.size && [...before.keys()].every((id) => this.tokens.has(id))
    this.lost = false
    if (!same || !this.subscription) this.subscribe()
    if (first) return []
    const changes = await this.readRoots(roots.filter((r) => this.tokens.get(r.item.id) !== r.token).map((r) => r.item.id))
    return same ? changes : "anything"
  }

  private async readRoots(ids: string[]): Promise<Change[]> {
    const changes: Change[] = []
    const read = new Map<string, string>()
    for (const rootId of ids) {
      let since = this.tokens.get(rootId)
      for (let more = since !== undefined; more; ) {
        let page: { changes: Omit<Change, "rootId">[]; next: string; more: boolean }
        try {
          page = await get(`/api/sync/roots/${rootId}/changes?since=${encodeURIComponent(since!)}`)
        } catch (err) {
          if (!(err instanceof HttpError) || ![403, 404, 410].includes(err.status)) throw err
          // It is gone, or this token is too old. The pages are told once the roots were
          // read again, or what happens until then would be missed.
          this.tokens.delete(rootId)
          this.lost = true
          window.setTimeout(() => this.look("all"), 1000)
          return []
        }
        changes.push(...page.changes.map((c) => ({ ...c, rootId })))
        since = page.next
        more = page.more
      }
      if (since) read.set(rootId, since)
    }
    // Only now, so that nothing is lost if a page can't be read.
    read.forEach((token, rootId) => this.tokens.set(rootId, token))
    return changes
  }

  private subscribe() {
    this.subscription?.unsubscribe()
    this.subscription = undefined
    const rootIds = [...this.tokens.keys()].slice(0, MAX_ROOTS)
    if (rootIds.length === 0) return
    const ended = () => {
      if (this.subscription === mine) this.subscription = undefined
      this.again()
    }
    const mine = client.subscribe({ query: ROOTS_CHANGED, variables: { rootIds } }).subscribe({
      next: ({ data }) => data && this.look(data.rootsChanged),
      error: ended,
      complete: ended, // the server ends it together with the session
    })
    this.subscription = mine
  }
}

class HttpError extends Error {
  readonly status: number
  constructor(status: number) {
    super(`the server answered ${status}`)
    this.status = status
  }
}

async function get<T>(url: string): Promise<T> {
  const res = await fetch(url)
  if (!res.ok) throw new HttpError(res.status)
  return res.json()
}

/** Whether changes show in a folder: in its items, or in itself and the folders above. */
export function touchesFolder(changes: Changes, folderId: string, above: string[], items: string[]): boolean {
  if (changes === "anything") return true
  const shown = new Set([folderId, ...above, ...items])
  return changes.some((c) => shown.has(c.id) || c.item?.parent_id === folderId)
}
