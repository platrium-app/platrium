import { lazy, Suspense, type ReactNode } from "react"
import { useAuth } from "@/contexts/AuthContext"
import { PageLoading } from "@/components/custom/PageLoading"

const SetupView = lazy(() => import("@/pages/setup/SetupView"))

/** Shows onboarding instead of the app while the server has no administrator. */
export function SetupGate({ children }: { children: ReactNode }) {
  const { needsSetup } = useAuth()
  if (!needsSetup) return <>{children}</>
  return (
    <Suspense fallback={<PageLoading fullScreen />}>
      <SetupView />
    </Suspense>
  )
}
