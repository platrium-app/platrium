import { Label } from "@/components/ui/label"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { poolName, type PoolNode } from "./types"

/** Chooses one of the storage pools. */
export function PoolSelect({
  pools,
  value,
  onChange,
  disabled,
}: {
  pools: Pick<PoolNode, "id" | "name">[]
  value: string
  onChange: (id: string) => void
  disabled?: boolean
}) {
  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor="storage-pool">Storage pool</Label>
      <Select
        value={value}
        onValueChange={(v) => v && onChange(v)}
        items={Object.fromEntries(pools.map((p) => [p.id, poolName(p)]))}
        disabled={disabled}
      >
        <SelectTrigger id="storage-pool" className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectGroup>
            {pools.map((p) => (
              <SelectItem key={p.id} value={p.id}>
                {poolName(p)}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
    </div>
  )
}
