// The server prefixes errors with their kind ("invalid: ...", "forbidden: ...")
// so the code can tell them apart; people only need the sentence after it.
const KIND_PREFIX = /^(invalid|forbidden|conflict|not found|unauthorized|storage full): /i

/** A message fit to show in a form, from whatever a failed request threw. */
export function errorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err ?? "")
  const text = raw.replace(KIND_PREFIX, "") || "Something went wrong. Please try again."
  return text.charAt(0).toUpperCase() + text.slice(1)
}

/** The server's stable error code, whichever shape Apollo wraps the error in. */
export function errorCode(err: unknown): string | undefined {
  const e = err as {
    errors?: { extensions?: { code?: string } }[]
    graphQLErrors?: { extensions?: { code?: string } }[]
  }
  return (
    e?.errors?.[0]?.extensions?.code ?? e?.graphQLErrors?.[0]?.extensions?.code
  )
}
