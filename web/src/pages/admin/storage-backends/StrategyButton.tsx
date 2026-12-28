import { useState } from "react"
import { useMutation } from "@apollo/client/react"
import { ListOrderedIcon, RepeatIcon } from "lucide-react"
import { FormDialog } from "@/components/custom/FormDialog"
import { OptionCards, type Option } from "@/components/custom/OptionCards"
import { Button } from "@/components/ui/button"
import type { StorageStrategy } from "@/graphql/graphql"
import { SET_STORAGE_POOL_STRATEGY } from "./backendQueries"
import { poolName, type PoolNode } from "./types"

const OPTIONS: Option<StorageStrategy>[] = [
  {
    value: "FILL",
    title: "Fill in order",
    description:
      "New files go to the oldest storage until it is full, and then to the next one.",
  },
  {
    value: "ROUND_ROBIN",
    title: "Round robin",
    description:
      "New files are split evenly across all storage in the pool. This shares the load, but it is not a backup: if one storage is lost, files that were split across it are damaged.",
  },
]

/** Shows how a pool spreads new files over its storage, and changes it. */
export function StrategyButton({ pool }: { pool: PoolNode }) {
  const [open, setOpen] = useState(false)
  const title = OPTIONS.find((o) => o.value === pool.strategy)?.title
  const Icon = pool.strategy === "FILL" ? ListOrderedIcon : RepeatIcon
  return (
    <>
      <Button
        variant="outline"
        size="xs"
        aria-label={`Strategy of ${poolName(pool)}: ${title}`}
        onClick={() => setOpen(true)}
      >
        <Icon />
        {title}
      </Button>
      {open && <StrategyDialog pool={pool} onClose={() => setOpen(false)} />}
    </>
  )
}

function StrategyDialog({
  pool,
  onClose,
}: {
  pool: PoolNode
  onClose: () => void
}) {
  const [strategy, setStrategy] = useState(pool.strategy)
  const [save] = useMutation(SET_STORAGE_POOL_STRATEGY)
  return (
    <FormDialog
      title="Storage strategy"
      description={`Choose which storage in ${poolName(pool)} gets new files.`}
      canSubmit={strategy !== pool.strategy}
      onClose={onClose}
      onSubmit={() => save({ variables: { id: pool.id, strategy } })}
    >
      {(saving) => (
        <>
          <OptionCards
            label="Which storage gets new files"
            options={OPTIONS}
            value={strategy}
            onChange={setStrategy}
            disabled={saving}
          />
          <p className="text-xs text-muted-foreground">
            A change counts for new files. Those already stored stay where they
            are. Storage that is full, disabled or unreachable is skipped.
          </p>
        </>
      )}
    </FormDialog>
  )
}
