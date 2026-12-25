import { TriangleAlert } from "lucide-react"
import type { WorkspaceProtocol } from "@/graphql/graphql"
import { PROTOCOLS } from "./protocols"

const CONDUIT_DOCS = "https://docs.platrium.org/architecture/conduit"

export function ConduitDocsLink() {
  return (
    <a
      href={CONDUIT_DOCS}
      target="_blank"
      rel="noopener noreferrer"
      className="font-medium underline underline-offset-2"
    >
      Learn about Conduit
    </a>
  )
}

export function NeedsConduit({ protocol }: { protocol: WorkspaceProtocol }) {
  return (
    <div className="flex gap-2 rounded-2xl bg-amber-500/10 px-3 py-2.5 text-xs text-amber-700 dark:text-amber-400">
      <TriangleAlert className="mt-0.5 size-3.5 shrink-0" />
      <p>
        {PROTOCOLS[protocol].label} apps need Platrium Conduit to open and save
        files. It has to be running, and the app has to reach it.{" "}
        <ConduitDocsLink />
      </p>
    </div>
  )
}
