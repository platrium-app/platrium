import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { BoxesIcon } from "lucide-react"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { Button } from "@/components/ui/button"
import { DeduplicationButton } from "./DeduplicationButton"
import { ADD_STORAGE_POOL } from "./poolQueries"
import { REFETCH } from "./useTenantStorage"

/** The buttons at the top of the page with the storage backends. */
export function StorageActions() {
  const [open, setOpen] = useState(false)
  const [add] = useMutation(ADD_STORAGE_POOL, REFETCH)
  return (
    <>
      <DeduplicationButton />
      <Button variant="outline" onClick={() => setOpen(true)}>
        <BoxesIcon className="size-4" />
        <span>Add pool</span>
      </Button>
      <NamePromptModal
        isOpen={open}
        onClose={() => setOpen(false)}
        title="Add storage pool"
        submitLabel="Add"
        onSubmit={async (name) => {
          await add({ variables: { name } })
        }}
      />
    </>
  )
}
