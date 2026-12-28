import { ApolloClient, ApolloLink, Observable } from "@apollo/client"
import { print } from "graphql"
import { createCache } from "web"
import { request } from "./native"

const clients = new Map<string, ApolloClient>()

/** Asks the server of an account. The Rust part adds the token. */
export function clientOf(key: string) {
  const known = clients.get(key)
  if (known) return known

  const link = new ApolloLink(
    ({ query, variables, operationName }) =>
      new Observable((observer) => {
        request(key, "POST", "/graphql", JSON.stringify({ query: print(query), variables, operationName }))
          .then(([status, body]) => {
            if (status !== 200) throw new Error(`The server answered with ${status}`)
            observer.next(JSON.parse(body))
            observer.complete()
          })
          .catch((e) => observer.error(e instanceof Error ? e : new Error(String(e))))
      })
  )
  const client = new ApolloClient({ link, cache: createCache() })
  clients.set(key, client)
  return client
}
