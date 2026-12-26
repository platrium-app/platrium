import React, { createContext, useContext, useEffect, useRef, useState } from "react"
import type { NetTransferEvent } from "platrium-sdk"
import { errorMessage } from "@/lib/errors"
import { loadSdk } from "@/lib/sdk"
import { FileTransferStack } from "@/components/custom/FileTransferStack"


interface UploadContextType {
  triggerUpload: (folderId: string) => void
  triggerFolderUpload: (folderId: string) => void
  cancelTransfer: (transferId: string) => Promise<void>
  clearCompleted: () => void
  transfers: NetTransferEvent[]
}

/** Names the uploads of this tab. */
let nextTransfer = 1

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
  // A transfer completes even if some of its files failed, so why they did is kept here.
  const [failures, setFailures] = useState<Record<string, string>>({})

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
        const transferId = `upload-${nextTransfer++}`
        for (const file of files) {
          batch.addFile(file.webkitRelativePath || file.name, file)
        }
        const result = await client.files().uploadBatch(folderId, batch, { transferId })
        const failed = result.outcomes.filter((o) => o.status === "failed")
        failed.forEach((o) => console.error(`Failed to upload ${o.path}: ${o.message}`))
        if (failed.length > 0) {
          const why = errorMessage(failed[0].message)
          const text = files.length === 1 ? why : `${failed.length} of ${result.outcomes.length} failed. ${why}`
          setFailures((prev) => ({ ...prev, [transferId]: text }))
        }
      } catch (err) {
        console.error("Upload failed:", err)
      }
    }

    // Allow picking the same files again.
    input.value = ""
  }

  const shown = transfers.map((t): NetTransferEvent => {
    const message = failures[t.transferId]
    return message && t.status.type === "Completed" ? { ...t, status: { type: "Error", message } } : t
  })

  return (

    <UploadContext.Provider value={{ triggerUpload, triggerFolderUpload, cancelTransfer, clearCompleted, transfers: shown }}>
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


