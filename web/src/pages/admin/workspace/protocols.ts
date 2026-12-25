import type { WorkspaceProtocol } from "@/graphql/graphql"

/** The types of app there are, and what the dialog asks and says for each. */
export const PROTOCOLS: Record<
  WorkspaceProtocol,
  { label: string; urlPlaceholder: string; needsConduit: boolean }
> = {
  WOPI: {
    label: "WOPI",
    urlPlaceholder: "Ex. https://document-editor.platrium.org",
    needsConduit: true,
  },
}

export const protocolLabels = Object.fromEntries(
  Object.entries(PROTOCOLS).map(([protocol, { label }]) => [protocol, label])
)
