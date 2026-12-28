import { useEffect, useState } from "react"
import { GET_ME } from "web"
import type { Account } from "./native"
import { clientOf } from "./server"

interface Profile {
  name: string
  organization: string
}

/** What an account is called. Without a connection, that is what it was called the last time. */
export function useProfile({ key, email, server }: Account): Profile {
  const place = `profile ${key}`
  const [profile, setProfile] = useState<Profile>(() => {
    const saved = localStorage.getItem(place)
    return saved ? JSON.parse(saved) : { name: email, organization: new URL(server).host }
  })

  useEffect(() => {
    clientOf(key)
      .query({ query: GET_ME })
      .then(({ data }) => {
        if (!data?.me) return
        const next = { name: data.me.displayName, organization: data.me.tenantName }
        localStorage.setItem(place, JSON.stringify(next))
        setProfile(next)
      })
      .catch(() => {}) // The status below says that the server is away.
  }, [key, place])

  return profile
}
