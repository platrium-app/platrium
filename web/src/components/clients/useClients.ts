import { useCallback, useEffect, useState } from "react"
import { useServer, type Server } from "@/universal/server"

export interface ClientInfo {
  id: string
  kind: "DEVICE" | "APP"
  name: string
  platform?: string
  app_version?: string
  created_at: string
  last_used_at: string
  expires_at?: string
  current: boolean
  /** Whether push notifications reach it. */
  push: boolean
}

async function fetchClients(server: Server): Promise<ClientInfo[]> {
  const res = await server.request("/api/auth/clients")
  if (!res.ok) throw new Error()
  return (await res.json()).clients
}

/** The devices and apps that are signed in as the current user. */
export function useClients() {
  const server = useServer()
  const [clients, setClients] = useState<ClientInfo[] | null>(null)
  const [error, setError] = useState("")

  const reload = useCallback(
    () =>
      fetchClients(server).then(
        (all) => {
          setClients(all)
          setError("")
        },
        () => setError("Could not load your devices and apps.")
      ),
    [server]
  )

  useEffect(() => {
    void reload()
  }, [reload])

  return { clients, error, reload }
}
