import { lazy, Suspense } from "react"
import { BrowserRouter, Routes, Route, Navigate, Outlet } from "react-router-dom"
import { TelescopeIcon } from "lucide-react"
import AuthAwareLayout from "./layouts/AuthAwareLayout"
import { UploadProvider } from "./contexts/UploadProvider"
import { BreadcrumbProvider } from "./contexts/BreadcrumbContext"
import { PageLoading } from "./components/custom/PageLoading"
import { PlaceholderView } from "./components/custom/PlaceholderView"

import LoginView from "./pages/LoginView"
import edition from "@edition"
import { ADMIN_PATH_PREFIX } from "./components/sidebar/nav-config"
import { ApolloProvider } from "@apollo/client/react"
import { client } from "./lib/apollo"

import { AuthProvider } from "./contexts/AuthContext"
import { LiveUpdatesProvider } from "./contexts/LiveUpdatesContext"
import { SetupGate } from "./components/auth/SetupGate"
import { RequireAuth } from "./components/auth/RequireAuth"
import { RequirePermission } from "./components/auth/RequirePermission"

// Each page is its own download, so signing in does not wait for the admin
// console or the file previews. The sign-in page itself comes with the app.
const FolderRootView = lazy(() => import("./pages/folder/FolderRootView"))
const DownloadFallbackView = lazy(() => import("./pages/DownloadFallbackView"))
const HomeView = lazy(() => import("./pages/HomeView"))
const SharedDrivesView = lazy(() => import("./pages/drives/SharedDrivesView"))
const SharedWithMeView = lazy(() => import("./pages/shared/SharedWithMeView"))
const RecentView = lazy(() => import("./pages/recent/RecentView"))
const TrashView = lazy(() => import("./pages/trash/TrashView"))
const AuthorizeView = lazy(() => import("./pages/AuthorizeView"))
const DevicesAppsView = lazy(() => import("./pages/DevicesAppsView"))
const AdminUsersView = lazy(() => import("./pages/admin/users/AdminUsersView"))
const AdminGroupsView = lazy(() => import("./pages/admin/groups/AdminGroupsView"))
const AdminStorageView = lazy(() => import("./pages/admin/storage/AdminStorageView"))
const AdminConfidentialityView = lazy(() => import("./pages/admin/confidentiality/AdminConfidentialityView"))
const AdminWorkspaceView = lazy(() => import("./pages/admin/workspace/AdminWorkspaceView"))
const AdminJobsView = lazy(() => import("./pages/admin/jobs/AdminJobsView"))
const AdminQueuesView = lazy(() => import("./pages/admin/queues/AdminQueuesView"))
const AdminStorageBackendsView = lazy(() => import("./pages/admin/storage-backends/AdminStorageBackendsView"))
const AdminIdentityProvidersView = lazy(() => import("./pages/admin/idp/AdminIdentityProvidersView"))
const FilePreviewView = lazy(() =>
  import("./pages/filepreview/FilePreviewCore").then((m) => ({ default: m.FilePreviewView }))
)

export function App() {
  return (
    <ApolloProvider client={client}>
      <AuthProvider>
        <BrowserRouter>
          <SetupGate>
            <LiveUpdatesProvider>
              <UploadProvider>
                <BreadcrumbProvider>
                  <Suspense fallback={<PageLoading fullScreen />}>
                    <Routes>
                      {/* Auth Routes */}
                      <Route path="/login" element={<LoginView />} />
                      <Route path="/login/:alias" element={<LoginView />} />

                      {/* Native apps and CLIs send users here to approve a sign-in. */}
                      <Route path="/authorize" element={<RequireAuth><AuthorizeView /></RequireAuth>} />

                      <Route path="/file/:id" element={<FilePreviewView />} />

                      {/*
                    One layout for every page that can show the app frame, so moving
                    between a folder and the rest keeps the sidebar mounted (and its
                    panel slide animating). Folders can be shared with anyone who has
                    the link, so visitors may try them too; the rest needs a sign-in.
                  */}
                      <Route element={<AuthAwareLayout />}>
                        <Route path="/folder/:id" element={<FolderRootView />} />

                        <Route element={<RequireAuth><Outlet /></RequireAuth>}>
                          <Route path="/" element={<Navigate to="/home" replace />} />
                          <Route path="/home" element={<HomeView />} />
                          <Route path="/recent" element={<RecentView />} />
                          <Route path="/shared" element={<SharedWithMeView />} />
                          <Route path="/trash" element={<TrashView />} />
                          <Route path="/shared-drives" element={<SharedDrivesView />} />
                          <Route path="/settings/devices" element={<DevicesAppsView />} />

                          {/* Admin console. The sidebar switches to its own panel under /admin. */}
                          <Route
                            path="/admin"
                            element={
                              <RequirePermission permission="USERS_READ">
                                <Outlet />
                              </RequirePermission>
                            }
                          >
                            <Route index element={<Navigate to="users" replace />} />
                            <Route path="users" element={<AdminUsersView />} />
                            <Route path="groups" element={<AdminGroupsView />} />
                            <Route
                              path="identity-providers"
                              element={
                                <RequirePermission permission="IDP_MANAGE">
                                  <AdminIdentityProvidersView />
                                </RequirePermission>
                              }
                            />
                            <Route
                              path="storage"
                              element={
                                <RequirePermission permission="STORAGE_MANAGE">
                                  <AdminStorageView />
                                </RequirePermission>
                              }
                            />
                            <Route
                              path="confidentiality"
                              element={
                                <RequirePermission permission="TAGS_MANAGE">
                                  <AdminConfidentialityView />
                                </RequirePermission>
                              }
                            />
                            <Route
                              path="workspace"
                              element={
                                <RequirePermission permission="WORKSPACE_MANAGE">
                                  <AdminWorkspaceView />
                                </RequirePermission>
                              }
                            />
                            <Route
                              path="storage-backends"
                              element={
                                <RequirePermission permission="STORAGE_BACKENDS_MANAGE">
                                  <AdminStorageBackendsView />
                                </RequirePermission>
                              }
                            />
                            <Route
                              path="jobs"
                              element={
                                <RequirePermission permission="JOBS_MANAGE">
                                  <AdminJobsView />
                                </RequirePermission>
                              }
                            />
                            <Route
                              path="queues"
                              element={
                                <RequirePermission permission="QUEUES_READ">
                                  <AdminQueuesView />
                                </RequirePermission>
                              }
                            />
                            {edition.adminPages.map(({ id, path, requires, view: View }) => (
                              <Route
                                key={id}
                                path={path.slice(ADMIN_PATH_PREFIX.length + 1)}
                                element={
                                  <RequirePermission permission={requires}>
                                    <View />
                                  </RequirePermission>
                                }
                              />
                            ))}
                          </Route>
                          <Route
                            path="/rawcontent/*"
                            element={<DownloadFallbackView />}
                          />
                          <Route path="/rawarchive" element={<DownloadFallbackView />} />
                          <Route
                            path="*"
                            element={
                              <PlaceholderView
                                icon={TelescopeIcon}
                                title="Page Not Found"
                                description="We've looked everywhere and the page you're looking for does not exist or has been moved."
                              />
                            }
                          />
                        </Route>
                      </Route>
                    </Routes>
                  </Suspense>
                </BreadcrumbProvider>
              </UploadProvider>
            </LiveUpdatesProvider>
          </SetupGate>
        </BrowserRouter>
      </AuthProvider>
    </ApolloProvider>
  )
}

export default App

