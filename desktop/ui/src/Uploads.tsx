import { useEffect, useMemo, type ReactNode } from "react"
import { FileTransferStack, UploadContext, useTransfers } from "web"
import { cancelTransfer, followTransfers, upload } from "./native"

/** Uploads with the SDK in the Rust part, in place of the browser's. */
export function Uploads({ onError, children }: { onError: (error: unknown) => void; children: ReactNode }) {
  const { transfers, follow, ended, clearCompleted } = useTransfers()
  useEffect(() => void followTransfers(follow).catch(console.error), [follow])

  const value = useMemo(() => {
    const start = (directories: boolean) => (folder: string) => {
      const transfer = crypto.randomUUID()
      upload(folder, transfer, directories).then((outcomes) => ended(transfer, outcomes), onError)
    }
    return {
      triggerUpload: start(false),
      triggerFolderUpload: start(true),
      cancelTransfer: async (id: string) => void (await cancelTransfer(id)),
      clearCompleted,
      transfers,
    }
  }, [transfers, ended, clearCompleted, onError])

  return (
    <UploadContext.Provider value={value}>
      {children}
      <FileTransferStack />
    </UploadContext.Provider>
  )
}
