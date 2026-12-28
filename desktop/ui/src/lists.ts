import { ApolloLink, Observable } from "@apollo/client"
import { ServerError } from "@apollo/client/errors"
import { client, FOLDER_PAGE_SIZE, GET_FOLDER_CONTENTS, GET_FOLDER_INFO } from "web"
import { checkConnection } from "./connection"
import { readLists, saveLists } from "./native"

const SAVE_EVERY = 5000

/** Without a connection, a query gets what is known. */
const known = new ApolloLink(
  (operation, forward) =>
    new Observable((observer) =>
      forward(operation).subscribe({
        next: (result) => observer.next(result),
        complete: () => observer.complete(),
        error: (error) => {
          const { query, variables } = operation
          // Further pages would be added to a list that has them already.
          if (!ServerError.is(error) || error.statusCode < 502) return observer.error(error)
          void checkConnection()
          const data = operation.operationType === "query" && !variables.after ? client.readQuery({ query, variables }) : null
          if (!data) return observer.error(new Error("The server can't be reached."))
          observer.next({ data })
          observer.complete()
        },
      })
    )
)
client.setLink(known.concat(client.link))
// What was there the last time is shown at once, and then what is there now.
client.defaultOptions = { watchQuery: { fetchPolicy: "cache-and-network", nextFetchPolicy: "cache-first" } }

let saved = ""

function save() {
  const { ROOT_QUERY, ...objects } = client.extract() as Record<string, object>
  // What was searched for would only pile up.
  const lists = Object.fromEntries(Object.entries(ROOT_QUERY ?? {}).filter(([field]) => !field.startsWith("search")))
  const text = JSON.stringify({ ...objects, ROOT_QUERY: lists })
  if (text === saved) return
  saved = text
  saveLists(text).catch(console.error)
}

/** Has the lists of files again that the page had when it was last open, and saves them from now on. */
export async function restoreLists() {
  const lists = await readLists()
  if (lists) {
    client.restore(JSON.parse(lists))
    client.cache.gc()
  }
  setInterval(save, SAVE_EVERY)
}

/** Asks for what the pages show of these items and of all folders in them, to have it without a connection. */
export async function learn(ids: readonly string[], signal: AbortSignal) {
  const due = [...ids]
  for (let id = due.pop(); id && !signal.aborted; id = due.pop()) {
    const { data } = await client.query({ query: GET_FOLDER_INFO, variables: { id }, fetchPolicy: "network-only" })
    if (data?.item?.type !== "FOLDER") continue
    let after: string | null | undefined
    do {
      const { data } = await client.query({
        query: GET_FOLDER_CONTENTS,
        // As a folder is shown at first.
        variables: { folderId: id, sort: { field: "NAME", descending: false }, first: FOLDER_PAGE_SIZE, after },
        fetchPolicy: "network-only",
      })
      const { edges, pageInfo } = data!.folderContents
      due.push(...edges.filter(({ node }) => node.type === "FOLDER").map(({ node }) => node.id))
      after = pageInfo.hasNextPage ? pageInfo.endCursor : null
    } while (after && !signal.aborted)
  }
}
