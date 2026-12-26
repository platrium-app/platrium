import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { FormDialog } from "@/components/custom/FormDialog"
import { LimitField } from "@/components/storage/LimitField"
import { bytesOf, draftOf, limitText } from "@/components/storage/limit"
import { Checkbox } from "@/components/ui/checkbox"
import { Label } from "@/components/ui/label"
import { GET_DRIVES } from "@/pages/drives/driveQueries"
import {
  driveTitle,
  SET_DRIVE_LIMIT,
  UPDATE_STORAGE_SETTINGS,
  type AdminDriveNode,
  type StorageSettings,
} from "./storageQueries"

/** The limits for all drives that don't have their own. */
export function DefaultLimitsDialog({
  settings,
  onClose,
}: {
  settings: StorageSettings
  onClose: () => void
}) {
  const [update] = useMutation(UPDATE_STORAGE_SETTINGS, {
    refetchQueries: ["StorageSettings", "AdminDrives", GET_DRIVES],
    awaitRefetchQueries: true,
  })
  const [privateDrives, setPrivateDrives] = useState(() => draftOf(settings.privateDriveQuota))
  const [sharedDrives, setSharedDrives] = useState(() => draftOf(settings.sharedDriveQuota))
  const [countVersions, setCountVersions] = useState(settings.countVersions)

  return (
    <FormDialog
      title="Default limits"
      description="For every drive without a limit of its own. If a drive already holds more, nothing is deleted, but it can't grow."
      onClose={onClose}
      onSubmit={() =>
        update({
          variables: {
            input: {
              privateDriveQuota: bytesOf(privateDrives),
              sharedDriveQuota: bytesOf(sharedDrives),
              countVersions,
            },
          },
        })
      }
    >
      {(saving) => (
        <>
          <LimitField label="Private drives" value={privateDrives} onChange={setPrivateDrives} disabled={saving} />
          <LimitField label="Shared drives" value={sharedDrives} onChange={setSharedDrives} disabled={saving} />
          <div className="flex items-start gap-2 py-1">
            <Checkbox
              id="count-versions"
              className="mt-0.5"
              checked={countVersions}
              onCheckedChange={(checked) => setCountVersions(checked === true)}
              disabled={saving}
            />
            <div className="flex flex-col gap-1">
              <Label htmlFor="count-versions">Old versions count toward the limits</Label>
              <p className="text-xs text-muted-foreground">
                What they use is shown either way.
              </p>
            </div>
          </div>
        </>
      )}
    </FormDialog>
  )
}

/** The limit of one drive. */
export function DriveLimitDialog({
  drive,
  settings,
  onClose,
}: {
  drive: AdminDriveNode
  settings: StorageSettings
  onClose: () => void
}) {
  const [setLimit] = useMutation(SET_DRIVE_LIMIT)
  const [limit, setLimitDraft] = useState(() =>
    draftOf(drive.limitKind === "CUSTOM" ? drive.metadata.storageQuota : null, drive.limitKind)
  )
  const byDefault = drive.owner ? settings.privateDriveQuota : settings.sharedDriveQuota

  return (
    <FormDialog
      title={drive.owner ? `Private drive of ${driveTitle(drive)}` : driveTitle(drive)}
      description="If the drive already holds more, nothing is deleted, but it can't grow."
      onClose={onClose}
      onSubmit={() =>
        setLimit({ variables: { driveId: drive.id, kind: limit.kind, bytes: bytesOf(limit) } })
      }
    >
      {(saving) => (
        <LimitField
          label="Limit"
          value={limit}
          onChange={setLimitDraft}
          defaultLabel={`Default (${limitText(byDefault)})`}
          disabled={saving}
        />
      )}
    </FormDialog>
  )
}
