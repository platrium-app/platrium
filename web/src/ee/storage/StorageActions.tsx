import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { BoxesIcon } from "lucide-react"
import { NamePromptModal } from "@/components/modals/NamePromptModal"
import { EnterpriseButton } from "../license/EnterpriseButton"
import { DeduplicationButton } from "./DeduplicationButton"
import { ADD_STORAGE_POOL } from "./poolQueries"
import { REFETCH, useFollowTenantStorage } from "./useTenantStorage"

/** The buttons at the top of the page with the storage backends. */
export function StorageActions() {
  // The cards of the pools show what this keeps up to date.
  useFollowTenantStorage()
  const [open, setOpen] = useState(false)
  const [add] = useMutation(ADD_STORAGE_POOL, REFETCH)
  return (
    <>
      <DeduplicationButton />
      <EnterpriseButton onClick={() => setOpen(true)}>
        <BoxesIcon className="size-4" />
        <span>Add Storage Pool</span>
      </EnterpriseButton>
      <NamePromptModal
        isOpen={open}
        onClose={() => setOpen(false)}
        title="Add Storage Pool"
        submitLabel="Add"
        onSubmit={async (name) => {
          await add({ variables: { name } })
        }}
      />
    </>
  )
}
