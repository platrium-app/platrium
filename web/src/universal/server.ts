import { createContext, useContext } from "react"

/** The server that a component talks to. */
export interface Server {
  /** Such as https://files.example.org, for links that people pass on. */
  address: string
  /** Like fetch, for a path on the server. */
  request(path: string, init?: RequestInit): Promise<Response>
}

/** Without a provider, it is the server that the page came from. */
export const ServerContext = createContext<Server>({
  address: window.location.origin,
  request: (path, init) => fetch(path, init),
})

export const useServer = () => useContext(ServerContext)
