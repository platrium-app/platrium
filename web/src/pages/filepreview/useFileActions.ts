import { useHost } from "@/universal/host";
import type { FilePreviewInfo } from "./PluginDefinition";

/** What can be done with a previewed file. Whoever sees it may also download it. */
export function useFileActions(info?: FilePreviewInfo | null) {
    const { fileActions } = useHost();
    if (!info) return [];
    return fileActions([{ id: info.fileId, name: info.fileName, type: "FILE", capabilities: ["DOWNLOAD"] }]);
}
