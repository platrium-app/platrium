import type { SamlConnectionQuery, SamlMetadataInput } from "@/graphql/graphql"
import type { ConnectionType } from "@/pages/admin/idp/connections/types"
import { SamlFields } from "./SamlFields"
import {
  CHECK_SAML_METADATA,
  CREATE_SAML_PROVIDER,
  NEW_SAML_PROVIDER,
  SAML_CONNECTION,
  UPDATE_SAML_CONNECTION,
} from "./samlQueries"

type Connection = SamlConnectionQuery["samlConnection"]
export type SamlMetadata = NonNullable<Connection["metadata"]>

export interface SamlState {
  serviceProvider: Connection["serviceProvider"]
  /** What an existing provider has now. */
  saved?: Connection
  source: "url" | "xml"
  url: string
  xml: string
  attributes: { subject: string; email: string; name: string }
}

/** The metadata that was entered, or nothing if the saved one stays. */
export function enteredMetadata(s: SamlState): SamlMetadataInput | undefined {
  if (s.source === "xml") {
    const xml = s.xml.trim()
    return xml ? { xml } : undefined
  }
  const url = s.url.trim()
  return url && url !== s.saved?.metadataUrl ? { url } : undefined
}

const metadataOf = (s: SamlState) => enteredMetadata(s) ?? { xml: "" }

export const samlConnection: ConnectionType<SamlState> = {
  type: "SAML",
  label: "SAML",
  description: "For providers and policies that ask for SAML 2.0.",
  load: async (client, provider) => {
    if (!provider) {
      const { data } = await client.query({
        query: NEW_SAML_PROVIDER,
        fetchPolicy: "no-cache",
      })
      return {
        serviceProvider: data!.newSamlProvider,
        source: "url",
        url: "",
        xml: "",
        attributes: { subject: "", email: "", name: "" },
      }
    }
    const { data } = await client.query({
      query: SAML_CONNECTION,
      variables: { id: provider.id },
      fetchPolicy: "no-cache",
    })
    const saved = data!.samlConnection
    const { subject, email, name } = saved.attributes
    return {
      serviceProvider: saved.serviceProvider,
      saved,
      source: saved.metadataUrl ? "url" : "xml",
      url: saved.metadataUrl ?? "",
      xml: "",
      attributes: { subject, email, name },
    }
  },
  Fields: SamlFields,
  check: (client, s) =>
    client.mutate({
      mutation: CHECK_SAML_METADATA,
      variables: { metadata: metadataOf(s) },
    }),
  create: async (client, common, s) => {
    await client.mutate({
      mutation: CREATE_SAML_PROVIDER,
      variables: {
        input: {
          ...common,
          id: s.serviceProvider.id,
          metadata: metadataOf(s),
          attributes: s.attributes,
        },
      },
    })
    return undefined
  },
  update: async (client, id, s) => {
    await client.mutate({
      mutation: UPDATE_SAML_CONNECTION,
      variables: {
        id,
        metadata: enteredMetadata(s),
        attributes: s.attributes,
      },
    })
  },
}
