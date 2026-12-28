import { createContext, useContext } from "react"
import type { NetTransferEvent } from "platrium-sdk"

interface UploadContextType {
  triggerUpload: (folderId: string) => void
  triggerFolderUpload: (folderId: string) => void
  cancelTransfer: (transferId: string) => Promise<void>
  clearCompleted: () => void
  transfers: NetTransferEvent[]
}

export const UploadContext = createContext<UploadContextType | null>(null)

export function useUpload() {
  const context = useContext(UploadContext)
  if (!context) {
    throw new Error("useUpload must be used within an UploadProvider")
  }
  return context
}
