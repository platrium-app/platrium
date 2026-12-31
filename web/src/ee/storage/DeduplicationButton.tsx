import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { BlendIcon } from "lucide-react"
import { FormDialog } from "@/components/custom/FormDialog"
import { OptionCards, type Option } from "@/components/custom/OptionCards"
import { Button } from "@/components/ui/button"
import type { DeduplicationScope } from "@/graphql/graphql"
import { LicenseBanner } from "../license/LicenseBanner"
import {
  DEDUPLICATION_SCOPE,
  SET_DEDUPLICATION_SCOPE,
} from "./deduplicationQueries"

const OPTIONS: Option<DeduplicationScope>[] = [
  {
    value: "TENANT",
    title: "Within each tenant",
    description:
      "Every tenant has its own copy. No two tenants share stored contents.",
  },
  {
    value: "CLUSTER",
    title: "Across all tenants",
    description:
      "One copy for the whole server. Saves the most space. Best when all tenants trust each other.",
  },
]

/** Shows between whom equal contents are stored once, and changes it. */
export function DeduplicationButton() {
  const { data } = useQuery(DEDUPLICATION_SCOPE, {
    fetchPolicy: "cache-and-network",
  })
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant="outline" onClick={() => setOpen(true)} disabled={!data}>
        <BlendIcon className="size-4" />
        <span>Deduplication</span>
      </Button>
      {open && data && (
        <DeduplicationDialog
          current={data.deduplicationScope}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  )
}

function DeduplicationDialog({
  current,
  onClose,
}: {
  current: DeduplicationScope
  onClose: () => void
}) {
  const [scope, setScope] = useState(current)
  const [save] = useMutation(SET_DEDUPLICATION_SCOPE, {
    refetchQueries: [DEDUPLICATION_SCOPE],
    awaitRefetchQueries: true,
  })
  return (
    <FormDialog
      title="Deduplication"
      description="Files are stored in chunks, and chunks with the same contents are stored only once. Choose who shares them."
      onClose={onClose}
      onSubmit={() => save({ variables: { scope } })}
    >
      {(saving) => (
        <>
          <LicenseBanner />
          <OptionCards
            label="Who shares a copy"
            options={OPTIONS}
            value={scope}
            onChange={setScope}
            disabled={saving}
          />
          <p className="text-xs text-muted-foreground">
            A change counts for new uploads. Files that are already stored stay
            as they are.
          </p>
        </>
      )}
    </FormDialog>
  )
}
