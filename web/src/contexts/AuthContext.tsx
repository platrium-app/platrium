import { createContext, useContext, useEffect, useState, type ReactNode } from "react"

export interface AuthUser {
  user_id: string
  tenant_id: string
  email: string
  /** The user's name as the server has it now. */
  display_name: string
  auth_kind?: "SESSION" | "DEVICE" | "APP"
}

interface AuthContextType {
  user: AuthUser | null
  isLoading: boolean
  error: Error | null
  /** The server has no administrator yet, and answers nothing but the setup. */
  needsSetup: boolean
  refreshAuth: () => Promise<void>
}

// eslint-disable-next-line react-refresh/only-export-components
export const AuthContext = createContext<AuthContextType>({
  user: null,
  isLoading: true,
  error: null,
  needsSetup: false,
  refreshAuth: async () => { },
})

async function fetchMe(): Promise<{ user: AuthUser | null; needsSetup?: boolean }> {
  const res = await fetch("/api/auth/me", {
    headers: {
      Accept: "application/json",
    },
  })
  if (res.ok) return { user: await res.json() }
  if (res.status === 503 && (await res.json().catch(() => null))?.code === "SETUP_REQUIRED") {
    return { user: null, needsSetup: true }
  }
  if (res.status !== 401) throw new Error("Failed to fetch user profile")
  return { user: null }
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<AuthUser | null>(null)
  const [isLoading, setIsLoading] = useState(true)
  const [error, setError] = useState<Error | null>(null)
  const [needsSetup, setNeedsSetup] = useState(false)

  const load = () =>
    fetchMe()
      .then((me) => {
        setUser(me.user)
        if (me.needsSetup) setNeedsSetup(true)
      })
      .catch((err: Error) => {
        setError(err)
        setUser(null)
      })
      .finally(() => setIsLoading(false))

  const refreshAuth = () => {
    setIsLoading(true)
    setError(null)
    return load()
  }

  useEffect(() => {
    load()
  }, [])

  return (
    <AuthContext.Provider value={{ user, isLoading, error, needsSetup, refreshAuth }}>
      {children}
    </AuthContext.Provider>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export function useAuth() {
  return useContext(AuthContext)
}
