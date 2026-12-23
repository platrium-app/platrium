import { lazy, Suspense, type ReactNode } from "react"
import { Navigate, useLocation } from "react-router-dom"
import { useAuth } from "@/contexts/AuthContext"
import { PageLoading } from "@/components/custom/PageLoading"

const SetupView = lazy(() => import("@/pages/setup/SetupView"))

/**
 * Sends every page to /setup while the server has no administrator, and /setup
 * to the app once it has one. Both replace the address, so the browser's Back
 * button never leads to a page that only sends people away again.
 */
export function SetupGate({ children }: { children: ReactNode }) {
  const { needsSetup, isLoading } = useAuth()
  const onSetup = useLocation().pathname === "/setup"

  if (needsSetup) {
    if (!onSetup) return <Navigate to="/setup" replace />
    return (
      <Suspense fallback={<PageLoading fullScreen />}>
        <SetupView />
      </Suspense>
    )
  }
  if (onSetup) {
    return isLoading ? <PageLoading fullScreen /> : <Navigate to="/" replace />
  }
  return <>{children}</>
}
