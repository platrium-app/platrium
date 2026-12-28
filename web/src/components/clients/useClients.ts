import { useCallback, useEffect, useState } from "react"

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

async function fetchClients(): Promise<ClientInfo[]> {
  const res = await fetch("/api/auth/clients")
  if (!res.ok) throw new Error()
  return (await res.json()).clients
}

/** The devices and apps that are signed in as the current user. */
export function useClients() {
  const [clients, setClients] = useState<ClientInfo[] | null>(null)
  const [error, setError] = useState("")

  const reload = useCallback(
    () =>
      fetchClients().then(
        (all) => {
          setClients(all)
          setError("")
        },
        () => setError("Could not load your devices and apps.")
      ),
    []
  )

  useEffect(() => {
    void reload()
  }, [reload])

  return { clients, error, reload }
}
