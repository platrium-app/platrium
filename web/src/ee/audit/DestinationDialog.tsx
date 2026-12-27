import { useState, type FormEvent } from "react"
import { useMutation } from "@apollo/client/react"
import { dialogLayout } from "@/components/custom/dialogLayout"
import { FormFields } from "@/components/server-form/FormFields"
import { startValues, toInput } from "@/components/server-form/values"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { errorMessage } from "@/lib/errors"
import { cn } from "@/lib/utils"
import {
  SAVE_AUDIT_DESTINATION,
  type Destination,
  type DestinationType,
} from "./auditQueries"

/** Asks where the audit log goes. The server only saves what a test event gets to. */
export function DestinationDialog({
  type,
  destination,
  onClose,
}: {
  type: DestinationType
  /** The one that is there already. */
  destination?: Destination
  onClose: () => void
}) {
  const [save, { loading }] = useMutation(SAVE_AUDIT_DESTINATION, {
    refetchQueries: ["AuditLog"],
    awaitRefetchQueries: true,
  })
  const [values, setValues] = useState(() =>
    startValues(type.fields, destination?.settings)
  )
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError(null)
    try {
      await save({
        variables: { type: type.id, settings: toInput(type.fields, values) },
      })
      onClose()
    } catch (err) {
      setError(errorMessage(err))
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !loading && onClose()}>
      <DialogContent className={cn(dialogLayout.content, "sm:max-w-lg")}>
        <DialogHeader className={dialogLayout.header}>
          <DialogTitle>
            {destination ? "Change destination" : "Set up the audit log"}
          </DialogTitle>
          <DialogDescription>
            {type.name}: {type.description}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className={dialogLayout.form}>
          <div className={dialogLayout.body}>
            <FormFields
              fields={type.fields}
              values={values}
              onChange={setValues}
              secretsSet={destination?.secretsSet}
              disabled={loading}
            />
          </div>
          {error && <p className={dialogLayout.error}>{error}</p>}
          <DialogFooter className={dialogLayout.footer}>
            <Button
              type="button"
              variant="outline"
              onClick={onClose}
              disabled={loading}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={loading}>
              {loading && <Spinner />}
              Test and save
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
