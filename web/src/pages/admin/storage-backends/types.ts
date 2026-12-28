import type {
  StorageBackendsQuery,
  StorageBackendTypesQuery,
} from "@/graphql/graphql"

export type BackendNode = StorageBackendsQuery["storageBackends"][number]
export type PoolNode = StorageBackendsQuery["storagePools"][number]
export type StepNode = BackendNode["steps"][number]
export type BackendType =
  StorageBackendTypesQuery["storageBackendTypes"][number]

/** The folder or bucket that it is. */
export const placeOf = (b: BackendNode) =>
  b.settings.find((s) => s.name === "mount_path" || s.name === "bucket")?.value

/** What to call it. One without a name goes by its bucket, or the end of its path. */
export const nameOf = (b: BackendNode) =>
  b.name || placeOf(b)?.replace(/^.+(\/[^/]+\/[^/]+)\/?$/, "…$1") || b.id

/** Whether it still has to be set up. */
export const inSetup = (b: BackendNode) =>
  b.state === "PROVISIONING" || b.state === "PROVISIONING_FAILED"

/** Whether it is being removed. */
export const isRemoving = (b: BackendNode) =>
  b.state === "DEPROVISIONING" || b.state === "DEPROVISIONING_FAILED"

/** The step that the setup or the removal is at. It is undefined once all are done. */
export const currentStep = (b: BackendNode) =>
  (isRemoving(b) ? b.teardown : b.steps).find((s) => s.state !== "DONE")

/** Whether the setup goes on only once an administrator did something. */
export const needsSomebody = (b: BackendNode) =>
  b.state === "PROVISIONING_FAILED" ||
  (b.state === "PROVISIONING" && currentStep(b)?.state === "BY_HAND")

/** Whether its files are on their way to another one, also if that is paused. */
export const isMoving = (b: BackendNode) =>
  b.move != null && b.move.state !== "DONE"

/** Where its files can go. */
export const moveTargets = (b: BackendNode, all: BackendNode[]) =>
  all.filter(
    (o) => o.id !== b.id && o.pool === b.pool && o.state === "CONNECTED"
  )

/** Those that new files go to. The server chooses in the same way. */
export const uploadTargets = (pool: PoolNode, backends: BackendNode[]) => {
  const all = backends.filter((b) => b.state === "CONNECTED")
  return pool.strategy === "FILL" ? all.slice(0, 1) : all
}

/** The pool that everything is in that has no other one. */
export const DEFAULT_POOL = "default"

export const poolName = (p: { id: string; name: string }) =>
  p.id === DEFAULT_POOL ? "Standard pool" : p.name

/** How far a move is, in a word or two. */
export const moveStage = (m: NonNullable<BackendNode["move"]>) =>
  m.waitsUntil
    ? "Waiting for uploads"
    : m.progress === 1
      ? "Finishing"
      : `${Math.floor(m.progress * 100)}%`
