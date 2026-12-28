import { useCallback, useEffect, useMemo, useState } from "react"
import { ApolloProvider } from "@apollo/client/react"
import { CircleAlert, Settings as SettingsIcon, Smartphone, X } from "lucide-react"
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom"
import {
  AuthContext,
  BreadcrumbProvider,
  Button,
  client,
  ClientList,
  FolderRootView,
  HomeView,
  HostContext,
  LiveUpdatesProvider,
  MainSidebarPanel,
  RecentView,
  RootLayout,
  SearchButton,
  SharedDrivesView,
  SharedWithMeView,
  SidebarShell,
  TrashView,
  useClients,
  useSetBreadcrumbs,
} from "web"
import { AccountMenu } from "./AccountMenu"
import { useIsAway } from "./connection"
import { learn } from "./lists"
import { agent, openWeb, type Account } from "./native"
import { SyncStatus } from "./SyncStatus"
import { Uploads } from "./Uploads"
import { useFiles } from "./useFiles"
import { usePolled } from "./usePolled"
import { profileOf } from "./useProfile"
import { Settings } from "./Settings"

const DEVICES = "/settings/devices"
const NOTICE_FOR = 10_000

/** The pages of the web app for one account, and what only an app on the computer can do. */
export function Window({
  all,
  account,
  onChoose,
  onAdd,
  onSignedOut,
}: {
  all: Account[]
  account: Account
  onChoose: (key: string) => void
  onAdd: () => void
  onSignedOut: (warning: string | null) => void
}) {
  const { answer: running, refresh } = usePolled(agent)
  const isAway = useIsAway()
  const known = running?.status?.accounts.find((a) => a.key === account.key)
  const status = known && isAway && !known.problem ? { ...known, problem: "unreachable" as const } : known
  const [notice, setNotice] = useState("")
  const onError = useCallback((error: unknown) => setNotice(error instanceof Error ? error.message : String(error)), [])
  const host = useFiles(account.server, running, refresh, onError)

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(""), NOTICE_FOR)
    return () => clearTimeout(timer)
  }, [notice])

  const kept = running?.kept
  const isConnected = !!status && !status.problem
  useEffect(() => {
    if (!kept || !isConnected) return
    const ended = new AbortController()
    // Without all of them, there is only less to see offline.
    learn(kept, ended.signal).catch(console.error)
    return () => ended.abort()
  }, [kept, isConnected])

  // The account says who it is, so this works without a connection.
  const auth = useMemo(
    () => ({
      user: { user_id: account.user_id, tenant_id: "", email: account.email, display_name: profileOf(account).name },
      isLoading: false,
      error: null,
      needsSetup: false,
      refreshAuth: async () => {},
    }),
    [account]
  )

  const layout = (
    <RootLayout
      sidebar={
        <SidebarShell
          header={<SearchButton className="w-full rounded-sm sm:w-full" />}
          footer={<AccountMenu {...{ all, account, onChoose, onAdd, onSignedOut }} />}
        >
          <MainSidebarPanel />
        </SidebarShell>
      }
      status={<SyncStatus agent={running} status={status} refresh={refresh} onSignIn={onAdd} onError={onError} />}
    />
  )

  return (
    <HostContext.Provider value={host}>
      <ApolloProvider client={client}>
        <AuthContext.Provider value={auth}>
          <BrowserRouter>
            <LiveUpdatesProvider>
              <Uploads onError={onError}>
                <BreadcrumbProvider>
                  <Routes>
                    <Route element={layout}>
                      <Route path="/home" element={<HomeView />} />
                      <Route path="/recent" element={<RecentView />} />
                      <Route path="/shared" element={<SharedWithMeView />} />
                      <Route path="/trash" element={<TrashView />} />
                      <Route path="/shared-drives" element={<SharedDrivesView />} />
                      <Route path="/folder/:id" element={<FolderRootView />} />
                      <Route path="/settings" element={<Settings account={account} />} />
                      <Route path={DEVICES} element={<Devices account={account} />} />
                      <Route path="*" element={<Navigate to="/home" replace />} />
                    </Route>
                  </Routes>
                </BreadcrumbProvider>
              </Uploads>
            </LiveUpdatesProvider>
          </BrowserRouter>
        </AuthContext.Provider>
      </ApolloProvider>
      {notice && (
        <div role="alert" className="fixed bottom-14 left-1/2 z-60 flex max-w-md -translate-x-1/2 items-center gap-3 rounded-2xl border bg-popover p-3 pl-4 text-sm shadow-lg">
          <CircleAlert className="size-4 shrink-0 text-destructive" />
          <span className="min-w-0 break-words">{notice}</span>
          <Button variant="ghost" size="icon-sm" aria-label="Dismiss" onClick={() => setNotice("")}>
            <X />
          </Button>
        </div>
      )}
    </HostContext.Provider>
  )
}

/** The browser shows new tokens, as they are never told to this app. */
function Devices({ account }: { account: Account }) {
  useSetBreadcrumbs([{ label: "Settings", href: "/settings", icon: SettingsIcon }, { label: "Devices & Apps", icon: Smartphone }])
  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col gap-8 overflow-auto p-2">
      <ClientList {...useClients()} onCreate={() => void openWeb(account.key, DEVICES)} />
    </div>
  )
}
