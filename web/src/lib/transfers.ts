type Metadata =
  | { type: "FileUploadEvent"; folder_id: string; file_name: string }
  | { type: "BatchUploadEvent"; folder_id: string; label: string }
  | { type: "BatchDownloadEvent"; label: string }
  | { type: "FileVersionUploadEvent"; file_id: string; file_name: string }
  | { type: "FileDownloadEvent"; file_id: string }

/**
 * How far an upload or download is, as every build of the SDK tells it. The desktop app has no
 * package of the SDK that this could come from.
 */
export interface Transfer {
  transferId: string
  direction: "Upload" | "Download"
  status:
    | { type: "Preparing" }
    | { type: "Transferring" }
    | { type: "Completed" }
    | { type: "Error"; message: string }
    | { type: "Cancelled" }
  bytesTransferred: number
  totalBytes: number
  filesTotal: number
  filesDone: number
  metadata: Metadata
}
