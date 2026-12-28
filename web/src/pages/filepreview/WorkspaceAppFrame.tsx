import { useEffect, useRef, useState } from "react"
import { useMutation } from "@apollo/client/react"
import { CloudAlertIcon } from "lucide-react"
import { PlaceholderView } from "@/components/custom/PlaceholderView"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { graphql } from "@/graphql"
import type { OpenInWorkspaceAppMutation } from "@/graphql/graphql"
import { errorMessage } from "@/lib/errors"
import type { FilePreviewInfo } from "./PluginDefinition"
import { useFileActions } from "./useFileActions"

const OPEN_IN_WORKSPACE_APP = graphql(`
  mutation OpenInWorkspaceApp($fileId: ID!) {
    openInWorkspaceApp(fileId: $fileId) {
      link
      token
      endsAt
    }
  }
`)

type Opened = OpenInWorkspaceAppMutation["openInWorkspaceApp"]

const FRAME = "workspace_frame"

/**
 * Sends the token to the app in a form, as WOPI wants it. So it is in no address, and with
 * that in no history or log.
 */
function submitTo(frame: string, { link, token, endsAt }: Opened) {
  const form = document.createElement("form")
  form.method = "post"
  form.action = link
  form.target = frame
  const fields = {
    access_token: token,
    access_token_ttl: String(Date.parse(endsAt as string)),
  }
  for (const [name, value] of Object.entries(fields)) {
    const input = document.createElement("input")
    input.type = "hidden"
    input.name = name
    input.value = value
    form.append(input)
  }
  document.body.append(form)
  form.submit()
  form.remove()
}

/** A file open in the WorkSpace app that the server chooses for it. */
export function WorkspaceAppFrame({
  info,
  appName,
}: {
  info: FilePreviewInfo
  appName: string
}) {
  const { fileId } = info
  const [action] = useFileActions(info)
  // The token stays out of Apollo's cache.
  const [open] = useMutation(OPEN_IN_WORKSPACE_APP, { fetchPolicy: "no-cache" })
  const [opened, setOpened] = useState<Opened | null>(null)
  const [error, setError] = useState<string | null>(null)
  const submitted = useRef<Opened | null>(null)

  useEffect(() => {
    let current = true
    open({ variables: { fileId } })
      .then(({ data }) => current && setOpened(data!.openInWorkspaceApp))
      .catch((err) => current && setError(errorMessage(err)))
    return () => {
      current = false
    }
  }, [open, fileId])

  useEffect(() => {
    if (!opened || submitted.current === opened) return
    submitted.current = opened
    submitTo(FRAME, opened)
  }, [opened])

  if (error) {
    return (
      <PlaceholderView
        icon={CloudAlertIcon}
        variant="error"
        title={`Couldn't open the file in ${appName}`}
        description={error}
        action={
          <Button size="lg" onClick={action.run}>
            <action.icon className="mr-2 h-4 w-4" />
            {action.label}
          </Button>
        }
      />
    )
  }
  if (!opened) {
    return (
      <PlaceholderView
        icon={Spinner}
        title="Hang tight!"
        description="We're opening the file."
        variant="ghost"
      />
    )
  }
  return (
    <iframe
      name={FRAME}
      title={appName}
      className="h-full w-full border-0 bg-white"
      sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals"
      allow="clipboard-read; clipboard-write; fullscreen"
    />
  )
}
