import edition from "@edition"
import { oidcConnection } from "./oidc"
import type { ConnectionType } from "./types"

// The list is heterogeneous (each entry has its own state), hence `any`: the
// dialog only ever hands an entry back its own state.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export const CONNECTION_TYPES: ConnectionType<any>[] = [
  oidcConnection,
  ...(edition.connectionTypes ?? []),
]

export function connectionFor(type: string) {
  return CONNECTION_TYPES.find((c) => c.type === type)
}
