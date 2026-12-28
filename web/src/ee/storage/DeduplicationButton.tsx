import { useState } from "react"
import { useMutation, useQuery } from "@apollo/client/react"
import { BlendIcon } from "lucide-react"
import { FormDialog } from "@/components/custom/FormDialog"
import { Button } from "@/components/ui/button"
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field"
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"
import type { DeduplicationScope } from "@/graphql/graphql"
import {
  DEDUPLICATION_SCOPE,
  SET_DEDUPLICATION_SCOPE,
} from "./deduplicationQueries"

const OPTIONS: {
  scope: DeduplicationScope
  title: string
  description: string
}[] = [
  {
    scope: "TENANT",
    title: "Within each organization",
    description:
      "Every organization has its own copy. No two organizations share stored contents.",
  },
  {
    scope: "CLUSTER",
    title: "Across all organizations",
    description:
      "One copy for the whole server. Saves the most space. Best when all organizations trust each other.",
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
      description="Files with the same contents are stored only once. Choose who shares that copy."
      onClose={onClose}
      onSubmit={() => save({ variables: { scope } })}
    >
      {(saving) => (
        <>
          <RadioGroup
            aria-label="Who shares a copy"
            value={scope}
            onValueChange={setScope}
            disabled={saving}
          >
            {OPTIONS.map((o) => (
              <FieldLabel key={o.scope} htmlFor={`scope-${o.scope}`}>
                <Field orientation="horizontal">
                  <FieldContent>
                    <FieldTitle>{o.title}</FieldTitle>
                    <FieldDescription>{o.description}</FieldDescription>
                  </FieldContent>
                  <RadioGroupItem value={o.scope} id={`scope-${o.scope}`} />
                </Field>
              </FieldLabel>
            ))}
          </RadioGroup>
          <p className="text-xs text-muted-foreground">
            A change counts for new uploads. Files that are already stored stay
            as they are.
          </p>
        </>
      )}
    </FormDialog>
  )
}
