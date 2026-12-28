import { Suspense, type ReactNode } from "react"
import { AppSidebar } from "@/components/sidebar/AppSidebar"
import { AppBreadcrumbs } from "@/components/custom/AppBreadcrumbs"
import { PageLoading } from "@/components/custom/PageLoading"
import { SearchButton } from "@/components/search/SearchButton"
import { Separator } from "@/components/ui/separator"
import {
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
} from "@/components/ui/sidebar"
import { useIsMobile } from "@/hooks/use-mobile"
import { cn } from "@/lib/utils"
import { useHost } from "@/universal/host"
import { Outlet, useLocation } from "react-router-dom"

/**
 * What identifies a page for the entrance animation. Moving between folders is
 * the same page showing different data, so it must not replay (or remount).
 */
function pageKey(pathname: string) {
  return pathname.replace(/^\/folder\/[^/]+/, "/folder")
}

export default function RootLayout({
  sidebar = <AppSidebar />,
  status,
}: {
  sidebar?: ReactNode
  /** Below the page. */
  status?: ReactNode
}) {
  const { pathname } = useLocation()
  const { isApp } = useHost()
  const isMobile = useIsMobile()
  return (
    <SidebarProvider open={isApp || undefined}>
      {sidebar}
      <SidebarInset className="flex h-screen flex-col overflow-hidden">
        <header className={cn("flex shrink-0 items-center gap-2 border-b px-4", isApp ? "h-12" : "h-16")}>
          {/* The sidebar of the desktop app always stays, if there is room. */}
          {(!isApp || isMobile) && (
            <>
              <SidebarTrigger className="-ml-1" />
              <Separator
                orientation="vertical"
                className="mr-2 data-[orientation=vertical]:h-full"
              />
            </>
          )}
          <div className="min-w-0 flex-1">
            <AppBreadcrumbs />
          </div>
          {/* The desktop app has it in the sidebar, if that can be seen. */}
          {(!isApp || isMobile) && <SearchButton />}
        </header>
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden p-4">
          <div
            key={pageKey(pathname)}
            className="flex min-h-0 flex-1 animate-in flex-col duration-150 fade-in-0 slide-in-from-bottom-1 motion-reduce:animate-none"
          >
            <Suspense fallback={<PageLoading />}>
              <Outlet />
            </Suspense>
          </div>
        </div>
        {status}
      </SidebarInset>
    </SidebarProvider>
  )
}
