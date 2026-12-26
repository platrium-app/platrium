import { cn } from "@/lib/utils"
import { readStorage, storageColor, storageText, type DriveStorage } from "./storage"

/** What a drive holds in words, and as a bar if it has a limit. */
export function StorageBar({ storage }: { storage: DriveStorage }) {
  const { files, versions, limit, percent } = readStorage(storage)
  const part = (bytes: number) => ({ width: `${(bytes / (limit || 1)) * 100}%` })

  return (
    <div className="min-w-0">
      <div className="truncate" title={storageText(storage)}>
        {storageText(storage)}
      </div>
      {percent !== null && (
        <div
          aria-hidden
          className={cn(
            "mt-1.5 flex h-1.5 max-w-64 overflow-hidden rounded-full bg-muted",
            storageColor(percent)
          )}
        >
          <div className="shrink-0 bg-current" style={part(files)} />
          <div className="shrink-0 bg-current opacity-45" style={part(versions)} />
        </div>
      )}
    </div>
  )
}
