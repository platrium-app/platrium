import React, { Suspense, useRef, useState, useEffect, useCallback } from "react";
import { useParams } from "react-router-dom";
import { previewRegistry } from "./PluginRegistry";
import { DEFAULT_MAX_PREVIEW_SIZE_BYTES, type FilePreviewInfo, type PreviewFeatures } from "./PluginDefinition";
import { FallbackPlugin } from "./plugins/FallbackPlugin";
import { WorkspaceAppFrame } from "./WorkspaceAppFrame";
import { FilePreviewMenuBar } from "./FilePreviewMenuBar";
import { Spinner } from "@/components/ui/spinner";
import { PlaceholderView } from "@/components/custom/PlaceholderView";
import { CloudAlertIcon } from "lucide-react";
import { constructRawContentUrl, parseFilenameFromContentDisposition } from "@/lib/utils";

import { useServiceWorkerReady } from "@/hooks/useServiceWorkerReady";
import { useMutation, useQuery } from "@apollo/client/react";
import { useAuth } from "@/contexts/AuthContext";
import { useHost } from "@/universal/host";
import { useFileActions } from "./useFileActions";
import { NOTE_OPENED } from "../recent/recentQueries";
import { graphql } from "@/graphql";

import { FilePreviewMenuProvider } from "./FilePreviewMenuContext";

const PREVIEW_ITEM = graphql(`
  query PreviewItem($id: ID!) {
    item(id: $id) {
      id
      parentId
      myCapabilities
      confidentiality {
        id
        name
        description
        color
      }
      ... on File {
        workspaceApp {
          id
          name
          canEdit
        }
      }
    }
  }
`);

interface FilePreviewCoreProps {
    fileId: string;
    isModal?: boolean;
    onClose?: () => void;
}

interface FileMetadata {
    name: string;
    mimeType: string;
    sizeBytes?: number;
}

const FilePreviewInner: React.FC<FilePreviewCoreProps> = ({ fileId, isModal, onClose }) => {
    const { isControlling } = useServiceWorkerReady(true);
    const { opensElsewhere } = useHost();
    // What the user may do with the file (for Share). A visitor without a session gets
    // nothing here, and then the actions that need access simply do not appear.
    const { data: itemData, loading: itemLoading } = useQuery(PREVIEW_ITEM, {
        variables: { id: fileId },
        errorPolicy: "ignore",
        fetchPolicy: "cache-and-network",
    });
    const item = itemData?.item;
    const app = item && "workspaceApp" in item ? item.workspaceApp : null;
    const signedIn = !!useAuth().user;
    const [noteOpened] = useMutation(NOTE_OPENED);
    useEffect(() => {
        // Only a list for the user, so nothing is lost if it fails.
        if (signedIn) noteOpened({ variables: { fileId } }).catch(() => {});
    }, [signedIn, fileId, noteOpened]);
    const [metadata, setMetadata] = useState<FileMetadata | null>(null);
    const [error, setError] = useState<Error | null>(null);
    const [features, setFeatures] = useState<PreviewFeatures>({});
    const [isContentLoaded, setIsContentLoaded] = useState(false);
    // Whether the user chose the WorkSpace app for a file that Platrium can show itself.
    const [editing, setEditing] = useState(false);
    const handleLoaded = useCallback(() => setIsContentLoaded(true), []);

    useEffect(() => {
        if (!isControlling) return;

        const resolveMetadata = async () => {
            try {
                const url = constructRawContentUrl(fileId);
                const response = await fetch(url, { method: "HEAD" });

                if (response.status === 502) throw new Error("The server can't be reached.");
                if (!response.ok) {
                    throw new Error(`HTTP error ${response.status}: ${response.statusText}`);
                }

                const mimeType = response.headers.get("content-type") || "application/unknown";
                const disposition = response.headers.get("content-disposition");
                const contentLength = response.headers.get("content-length");
                const fileName = parseFilenameFromContentDisposition(disposition, fileId);
                const sizeBytes = contentLength ? parseInt(contentLength, 10) : undefined;

                setMetadata({
                    name: fileName,
                    mimeType,
                    sizeBytes,
                });
            } catch (err) {
                setError(err instanceof Error ? err : new Error("Failed to load file metadata"));
            }
        };

        resolveMetadata();
    }, [fileId, isControlling]);

    const containerClasses = isModal
        ? "flex flex-col h-screen w-screen bg-transparent text-foreground overflow-hidden relative"
        : "flex flex-col h-screen w-screen bg-background text-foreground overflow-hidden relative";

    const pluginDefinition = metadata ? previewRegistry.getPluginForMimeType(metadata.mimeType) : null;
    const effectiveMaxSize = pluginDefinition?.maxSizeBytes !== undefined
        ? pluginDefinition.maxSizeBytes
        : DEFAULT_MAX_PREVIEW_SIZE_BYTES;
    const isTooLarge = metadata && effectiveMaxSize > 0 && metadata.sizeBytes !== undefined && metadata.sizeBytes > effectiveMaxSize;

    const fileInfo: FilePreviewInfo | null = metadata ? {
        fileId,
        fileName: metadata.name,
        mimeType: metadata.mimeType,
        sizeBytes: metadata.sizeBytes,
        capabilities: item?.myCapabilities,
        parentId: item?.parentId,
        confidentiality: item?.confidentiality,
    } : null;

    const PluginComponent = pluginDefinition?.component;
    const FallbackComponent = FallbackPlugin.component;

    const maxMb = (effectiveMaxSize / (1024 * 1024)).toFixed(0);
    const fileMb = metadata?.sizeBytes ? (metadata.sizeBytes / (1024 * 1024)).toFixed(1) : undefined;

    // Files that Platrium has no preview for open in a WorkSpace app at once, if there is one.
    const noPreview = pluginDefinition === FallbackPlugin;
    const inApp = !!metadata && !!app && (editing || noPreview);
    const mayBeInApp = noPreview && !itemData && itemLoading;

    // What failed may work in another program, unless the server is away.
    const hasPreview = !noPreview && !isTooLarge && !error;
    const [openElsewhere] = useFileActions(fileInfo);
    const goesElsewhere =
        !!isModal && !!openElsewhere && !app && (!!itemData || !itemLoading) && opensElsewhere(hasPreview);
    const gone = useRef(false);
    useEffect(() => {
        if (!goesElsewhere || gone.current) return;
        gone.current = true;
        openElsewhere.run();
        onClose?.();
    });

    const showPluginContent = isControlling && metadata && (isTooLarge || isContentLoaded);

    return (
        <div className={containerClasses}>
            {/* Top Toolbar using FilePreviewMenuBar - rendered from frame 1 */}
            <FilePreviewMenuBar
                info={fileInfo}
                features={features}
                isModal={isModal}
                onClose={onClose}
                editIn={app?.canEdit && !inApp ? { name: app.name, onClick: () => setEditing(true) } : undefined}
            />

            {/* Content Area - fixed height (flex-1) from frame 1 */}
            <div className="flex-1 flex flex-col min-h-0 w-full overflow-hidden bg-background/35 dark:bg-transparent relative items-center justify-center">
                {error && !goesElsewhere ? (
                    <PlaceholderView
                        icon={CloudAlertIcon}
                        title="Failed to Fetch File"
                        description={`The following Error Occured: ${error.message}`}
                        variant="error"
                    />
                ) : inApp ? (
                    <WorkspaceAppFrame key={fileId} info={fileInfo!} appName={app.name} />
                ) : !showPluginContent || mayBeInApp || goesElsewhere ? (
                    <>
                        <PlaceholderView
                            icon={Spinner}
                            title="Hang tight!"
                            description="We're fetching the information about the file."
                            variant="ghost"
                        />
                        {fileInfo && PluginComponent && !isTooLarge && !mayBeInApp && !goesElsewhere && (
                            <div className="hidden">
                                <Suspense fallback={null}>
                                    <PluginComponent
                                        info={fileInfo}
                                        registerFeatures={setFeatures}
                                        onLoaded={handleLoaded}
                                        onError={setError}
                                    />
                                </Suspense>
                            </div>
                        )}
                    </>
                ) : isTooLarge ? (
                    <FallbackComponent
                        info={fileInfo!}
                        registerFeatures={setFeatures}
                        title="File Too Large to Preview"
                        description={`This file${fileMb ? ` (${fileMb} MB)` : ""} exceeds the ${maxMb} MB preview limit.`}
                        onLoaded={handleLoaded}
                    />
                ) : (
                    PluginComponent && (
                        <PluginComponent
                            info={fileInfo!}
                            registerFeatures={setFeatures}
                            onLoaded={handleLoaded}
                            onError={setError}
                        />
                    )
                )}
            </div>
        </div>
    );
};

export const FilePreviewCore: React.FC<FilePreviewCoreProps> = (props) => {
    return (
        // The key makes another file start afresh.
        <FilePreviewMenuProvider key={props.fileId}>
            <FilePreviewInner {...props} />
        </FilePreviewMenuProvider>
    );
};

export function FilePreviewView() {
    const { id } = useParams<{ id: string }>();
    return <FilePreviewCore fileId={id!} />;
}

export default FilePreviewCore;
