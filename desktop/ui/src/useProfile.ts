import { useEffect } from "react"
import { usePermissions } from "web"
import type { Account } from "./native"

/** What an account is called, as of the last time that it was shown. */
export function profileOf({ key, email, server }: Account): { name: string; organization: string } {
  const saved = localStorage.getItem(`profile ${key}`)
  return saved ? JSON.parse(saved) : { name: email, organization: new URL(server).host }
}

/** What the account that is shown is called. */
export function useProfile(account: Account) {
  const { me } = usePermissions()
  const profile = me ? { name: me.displayName, organization: me.tenantName } : profileOf(account)
  const text = me && JSON.stringify(profile)
  useEffect(() => {
    if (text) localStorage.setItem(`profile ${account.key}`, text)
  }, [account.key, text])
  return profile
}
