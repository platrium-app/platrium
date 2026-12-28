import React, { useEffect } from "react";
import type { FilePreviewPluginProps, PluginDefinition } from "../PluginDefinition";
import { Button } from "@/components/ui/button";
import { PlaceholderView } from "@/components/custom/PlaceholderView";
import { useFileActions } from "../useFileActions";
import { AlertTriangle } from "lucide-react";

const EMPTY_FEATURES = {};

// eslint-disable-next-line react-refresh/only-export-components
const FallbackPluginComponent: React.FC<FilePreviewPluginProps> = ({
  info,
  registerFeatures,
  title,
  description,
  onLoaded,
}) => {
  useEffect(() => {
    // Fallback plugin doesn't have special features like zoom or pages.
    registerFeatures(EMPTY_FEATURES);
    onLoaded();
  }, [registerFeatures, onLoaded]);

  const [action] = useFileActions(info);

  const displayTitle = title || "No Preview Available";
  const displayDescription =
    description ||
    "There is no preview for this type of file.";

  return (
    <PlaceholderView
      icon={AlertTriangle}
      title={displayTitle}
      description={displayDescription}
      variant="warning"
      className="h-full w-full"
      action={
        <Button onClick={action.run} size="lg">
          <action.icon className="mr-2 h-4 w-4" />
          {action.label}
        </Button>
      }
    />
  );
};

export const FallbackPlugin: PluginDefinition = {
  id: "fallback",
  name: "Fallback Previewer",
  supportedMimeTypes: [], // Fallback matches nothing natively, it's used when no match is found
  component: FallbackPluginComponent,
};
