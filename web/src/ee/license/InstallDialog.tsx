import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { CopyField } from "@/components/custom/CopyField"
import { FormDialog } from "@/components/custom/FormDialog"
import { Label } from "@/components/ui/label"
import { Textarea } from "@/components/ui/textarea"
import {
  ENTERPRISE_AVAILABLE,
  INSTALL_LICENSE,
  LICENSE,
} from "./licenseQueries"

/** Shows what a license is issued for, and takes the license. */
export function InstallDialog({
  request,
  onClose,
}: {
  request: string
  onClose: () => void
}) {
  const [text, setText] = useState("")
  const [install] = useMutation(INSTALL_LICENSE, {
    refetchQueries: [LICENSE, ENTERPRISE_AVAILABLE],
    awaitRefetchQueries: true,
  })
  return (
    <FormDialog
      title="Add license"
      description="A license is issued for one installation, and works only there."
      submitLabel="Add license"
      canSubmit={text.trim() !== ""}
      onSubmit={() => install({ variables: { text } })}
      onClose={onClose}
    >
      {(saving) => (
        <>
          <CopyField
            label="License request"
            text={request}
            hint="Whoever issues the license needs this. It has no secrets in it."
          />
          <div className="flex flex-col gap-2">
            <Label htmlFor="license-text">License</Label>
            <Textarea
              id="license-text"
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder="platrium_license_v1…"
              spellCheck={false}
              autoComplete="off"
              disabled={saving}
              className="field-sizing-fixed h-28 font-mono text-xs break-all md:text-xs"
            />
          </div>
        </>
      )}
    </FormDialog>
  )
}
