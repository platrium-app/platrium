import { CREATE_IDENTITY_PROVIDER, UPDATE_OIDC_CONFIG } from "../idpQueries"
import type { ConnectionType } from "./types"
import { OidcFields } from "./OidcFields"

export interface OidcState {
  issuer: string
  clientId: string
  clientSecret: string
  /** Extra scopes, separated by spaces or commas. `openid` is always requested. */
  scopes: string
  /** The claim that people are known by. */
  subjectClaim: string
  emailClaim: string
  nameClaim: string
  pictureClaim: string
  requireEmailVerified: boolean
  extraParams: { name: string; value: string }[]
  /** The address to register with the provider; known once it exists. */
  redirectUri?: string
}

const splitList = (s: string) => s.split(/[\s,]+/).filter(Boolean)
const params = (s: OidcState) =>
  s.extraParams
    .map((p) => ({ name: p.name.trim(), value: p.value }))
    .filter((p) => p.name)

export const oidcConnection: ConnectionType<OidcState> = {
  type: "OIDC",
  label: "OpenID Connect",
  description: "The easiest choice, if your provider offers it.",
  load: async (_, provider) => {
    const config = provider?.config
    const c = config?.__typename === "OidcConfig" ? config : null
    return {
      issuer: c?.issuer ?? "",
      clientId: c?.clientId ?? "",
      clientSecret: "",
      scopes: (c?.scopes ?? ["email", "profile"]).join(" "),
      subjectClaim: c?.subjectClaim ?? "sub",
      emailClaim: c?.emailClaim ?? "",
      nameClaim: c?.nameClaim ?? "",
      pictureClaim: c?.pictureClaim ?? "",
      requireEmailVerified: c?.requireEmailVerified ?? true,
      extraParams: (c?.extraAuthParams ?? []).map((a) => ({ ...a })),
      redirectUri: c?.redirectUri,
    }
  },
  Fields: OidcFields,
  create: async (client, common, s) => {
    const { data } = await client.mutate({
      mutation: CREATE_IDENTITY_PROVIDER,
      variables: {
        input: {
          ...common,
          config: {
            oidc: {
              issuer: s.issuer.trim(),
              clientId: s.clientId.trim(),
              clientSecret: s.clientSecret,
              scopes: splitList(s.scopes),
              subjectClaim: s.subjectClaim,
              emailClaim: s.emailClaim.trim() || undefined,
              nameClaim: s.nameClaim.trim() || undefined,
              pictureClaim: s.pictureClaim.trim() || undefined,
              requireEmailVerified: s.requireEmailVerified,
              extraAuthParams: params(s),
            },
          },
        },
      },
    })
    const config = data?.createIdentityProvider.config
    return config?.__typename === "OidcConfig" ? config.redirectUri : undefined
  },
  update: async (client, id, s) => {
    await client.mutate({
      mutation: UPDATE_OIDC_CONFIG,
      variables: {
        id,
        input: {
          clientId: s.clientId.trim(),
          // Empty keeps the stored secret.
          clientSecret: s.clientSecret || undefined,
          scopes: splitList(s.scopes),
          subjectClaim: s.subjectClaim,
          emailClaim: s.emailClaim.trim(),
          nameClaim: s.nameClaim.trim(),
          pictureClaim: s.pictureClaim.trim(),
          requireEmailVerified: s.requireEmailVerified,
          extraAuthParams: params(s),
        },
      },
    })
  },
}
