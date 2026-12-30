import type { ComponentType } from "react"
import type { ApolloClient } from "@apollo/client"
import type { IdentityProviderNode } from "../types"

export interface ConnectionFieldsProps<S> {
  state: S
  onChange: (next: S) => void
  /** Whether the provider exists already. */
  editing: boolean
  disabled: boolean
}

/** What every new provider has, whatever its type. */
export interface CommonSettings {
  name: string
  jitUsers: boolean
  defaultRole: string
  allowedEmailDomains: string[]
}

/**
 * Everything the admin console knows about one kind of identity provider. The
 * settings every provider shares (name, how users are created) are rendered
 * once by the dialog; a type only contributes its connection settings. An
 * edition can add types of its own.
 */
export interface ConnectionType<S> {
  /** Matches `IdentityProvider.type`. */
  type: string
  label: string
  description: string
  /** What the fields start with, for a new provider or an existing one. */
  load: (client: ApolloClient, provider?: IdentityProviderNode) => Promise<S>
  Fields: ComponentType<ConnectionFieldsProps<S>>
  /** Finds mistakes in the settings of a new provider before the next step. */
  check?: (client: ApolloClient, state: S) => Promise<unknown>
  /**
   * Adds a provider. Returns the redirect URL if it still has to be entered
   * there, because nobody knew it before.
   */
  create: (
    client: ApolloClient,
    common: CommonSettings,
    state: S
  ) => Promise<string | undefined>
  /** Saves changed connection settings of an existing provider. */
  update: (client: ApolloClient, id: string, state: S) => Promise<void>
}
