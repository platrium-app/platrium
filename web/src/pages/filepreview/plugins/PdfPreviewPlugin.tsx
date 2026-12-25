import { lazy } from "react"
import type { PluginDefinition } from "../PluginDefinition"

// eslint-disable-next-line react-refresh/only-export-components
export const PdfPreviewPlugin: PluginDefinition = {
  id: "pdf-previewer",
  name: "PDF Previewer",
  supportedMimeTypes: ["application/pdf"],
  maxSizeBytes: 500 * 1024 * 1024, // 500 MB (because it is completely virtualized and streamed via range requests)
  // PDF.js is large, so it is only fetched to show a PDF.
  component: lazy(() => import("./PdfPreview")),
}

export default PdfPreviewPlugin
