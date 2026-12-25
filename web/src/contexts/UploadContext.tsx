import React, { createContext, useContext, useEffect, useRef, useState } from "react"
import type { NetTransferEvent } from "platrium-sdk"
import { loadSdk } from "@/lib/sdk"
import { FileTransferStack } from "@/components/custom/FileTransferStack"


interface UploadContextType {
  triggerUpload: (folderId: string) => void
  triggerFolderUpload: (folderId: string) => void
  cancelTransfer: (transferId: string) => Promise<void>
  clearCompleted: () => void
  transfers: NetTransferEvent[]
}

const UploadContext = createContext<UploadContextType | null>(null)

// eslint-disable-next-line react-refresh/only-export-components
export function useUpload() {
  const context = useContext(UploadContext)
  if (!context) {
    throw new Error("useUpload must be used within an UploadProvider")
  }
  return context
}

export function UploadProvider({ children }: { children: React.ReactNode }) {
  const fileInputRef = useRef<HTMLInputElement>(null)
  const folderInputRef = useRef<HTMLInputElement>(null)
  const targetFolderIdRef = useRef<string | null>(null)

  const [transfers, setTransfers] = useState<NetTransferEvent[]>([])

  // Follows the SDK's transfer events, from the first upload on.
  const unsubscribeRef = useRef<(() => void) | null>(null)
  const mountedRef = useRef(false)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      unsubscribeRef.current?.()
      unsubscribeRef.current = null
    }
  }, [])

  const loadUploads = async () => {
    const sdk = await loadSdk()
    if (!unsubscribeRef.current && mountedRef.current) {
      const subscription = sdk.client.files().onTransferEvent((event: NetTransferEvent) => {
        setTransfers((prev) => {
          const existingIdx = prev.findIndex((t) => t.transferId === event.transferId)
          if (existingIdx >= 0) {
            const updated = [...prev]
            updated[existingIdx] = event
            return updated
          } else {
            return [event, ...prev]
          }
        })
      })
      unsubscribeRef.current = () => subscription.unsubscribe()
    }
    return sdk
  }

  /** Fetches the SDK while the user is still picking files. A failure shows up on upload. */
  const warmUp = () => void loadUploads().catch(() => {})

  const triggerUpload = (folderId: string) => {
    targetFolderIdRef.current = folderId
    fileInputRef.current?.click()
    warmUp()
  }

  const triggerFolderUpload = (folderId: string) => {
    targetFolderIdRef.current = folderId
    folderInputRef.current?.click()
    warmUp()
  }

  const cancelTransfer = async (transferId: string) => {
    try {
      const { client } = await loadSdk()
      await client.files().cancelUpload(transferId)
    } catch (err) {
      console.error(`Failed to cancel transfer ${transferId}:`, err)
    }
  }

  const clearCompleted = () => {
    setTransfers((prev) =>
      prev.filter((t) => t.status.type === "Preparing" || t.status.type === "Transferring")
    )
  }



  /**
   * Uploads everything the picker returned as one batch: one plan, shared presign
   * calls and a single transfer card, whether it is one file, several, or a folder
   * (a folder pick gives each file its path, such as "Photos/Trip/a.jpg").
   */
  const handlePicked = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const input = e.target
    const files = Array.from(input.files ?? [])
    const folderId = targetFolderIdRef.current
    targetFolderIdRef.current = null

    if (files.length > 0 && folderId) {
      try {
        const { client, UploadBatch } = await loadUploads()
        const batch = new UploadBatch()
        for (const file of files) {
          batch.addFile(file.webkitRelativePath || file.name, file)
        }
        const result = await client.files().uploadBatch(folderId, batch, {})
        for (const outcome of result.outcomes) {
          if (outcome.status === "failed") {
            console.error(`Failed to upload ${outcome.path}: ${outcome.message}`)
          }
        }
      } catch (err) {
        console.error("Upload failed:", err)
      }
    }

    // Allow picking the same files again.
    input.value = ""
  }

  return (

    <UploadContext.Provider value={{ triggerUpload, triggerFolderUpload, cancelTransfer, clearCompleted, transfers }}>
      {children}

      {/* Hidden inputs for the native OS pickers: files, and a whole folder */}
      <input
        type="file"
        multiple
        ref={fileInputRef}
        onChange={handlePicked}
        style={{ display: "none" }}
      />
      <input
        type="file"
        multiple
        ref={folderInputRef}
        onChange={handlePicked}
        style={{ display: "none" }}
        {...({ webkitdirectory: "", directory: "" } as React.InputHTMLAttributes<HTMLInputElement>)}
      />

      {/* Floating Desktop Transfer Manager Stack */}
      <FileTransferStack />
    </UploadContext.Provider>
  )
}


