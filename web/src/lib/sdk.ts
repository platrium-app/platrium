import type { PlatriumClient } from "platrium-sdk"

type Sdk = typeof import("platrium-sdk") & { client: PlatriumClient }

let loading: Promise<Sdk> | undefined

/**
 * The file SDK and a client for this server. It is a large download that only
 * transfers need, so it is fetched on first use and then kept.
 */
export function loadSdk(): Promise<Sdk> {
  loading ??= import("platrium-sdk")
    .then(async (sdk) => {
      await sdk.default()
      const client = new sdk.PlatriumClient(`${window.location.origin}/api`)
      return { ...sdk, client }
    })
    .catch((err) => {
      loading = undefined // let the next attempt try again
      throw err
    })
  return loading
}
