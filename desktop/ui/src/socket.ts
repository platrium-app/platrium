import { checkConnection } from "./connection"
import { socketClose, socketOpen, socketSend } from "./native"

/**
 * In place of the browser's, for live updates: the Rust part makes the connection and adds the
 * token. It has what graphql-ws uses, and leads to the server of the account wherever it is told to.
 */
class Socket {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSING = 2
  static readonly CLOSED = 3

  readyState = Socket.CONNECTING
  onopen?: () => void
  onmessage?: (event: { data: string }) => void
  onerror?: (error: unknown) => void
  onclose?: (event: { code: number; reason: string; wasClean: boolean }) => void
  private id: Promise<number>

  constructor() {
    this.id = socketOpen((event) => {
      if (event === "open") {
        this.readyState = Socket.OPEN
        this.onopen?.()
      } else if ("text" in event) {
        this.onmessage?.({ data: event.text })
      } else {
        this.ended(event.closed)
      }
    })
    this.id.catch(() => this.ended(1006))
  }

  send(text: string) {
    void this.id.then((id) => socketSend(id, text))
  }

  close() {
    this.readyState = Socket.CLOSING
    void this.id.then(socketClose, () => {})
  }

  private ended(code: number) {
    this.readyState = Socket.CLOSED
    if (code !== 1000) void checkConnection()
    this.onclose?.({ code, reason: "", wasClean: code === 1000 })
  }
}

Object.assign(window, { WebSocket: Socket })
