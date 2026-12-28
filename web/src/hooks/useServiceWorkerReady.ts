import { useEffect, useState } from "react";
import { useHost } from "@/universal/host";

export interface ServiceWorkerStatus {
  isSupported: boolean;
  isReady: boolean;
  isControlling: boolean;
  hasError: boolean;
}

/**
 * Custom hook to monitor Service Worker readiness and trigger an automatic reload
 * once the Service Worker becomes active and controlling the page.
 */
export function useServiceWorkerReady(autoReloadOnReady = true): ServiceWorkerStatus {
  // The desktop app answers the requests itself.
  const { isApp } = useHost();
  const [status, setStatus] = useState<ServiceWorkerStatus>(() => {
    const isSupported = typeof window !== "undefined" && "serviceWorker" in navigator;
    const isControlling = isApp || (isSupported && !!navigator.serviceWorker.controller);
    return {
      isSupported,
      isReady: isControlling,
      isControlling,
      hasError: !isApp && !isSupported,
    };
  });

  useEffect(() => {
    // If SW is already controlling the client, we are ready
    if (!status.isSupported || status.isControlling) return;

    let isMounted = true;

    const onControllerChange = () => {
      if (!isMounted) return;
      if (autoReloadOnReady) {
        window.location.reload();
      } else {
        setStatus({
          isSupported: true,
          isReady: true,
          isControlling: true,
          hasError: false,
        });
      }
    };

    navigator.serviceWorker.addEventListener("controllerchange", onControllerChange);

    // Wait for SW ready resolution
    navigator.serviceWorker.ready
      .then(() => {
        if (!isMounted) return;
        if (autoReloadOnReady && !navigator.serviceWorker.controller) {
          setTimeout(() => {
            window.location.reload();
          }, 300);
        } else {
          setStatus({
            isSupported: true,
            isReady: true,
            isControlling: !!navigator.serviceWorker.controller,
            hasError: false,
          });
        }
      })
      .catch(() => {
        if (isMounted) {
          setStatus((prev) => ({ ...prev, hasError: true }));
        }
      });

    return () => {
      isMounted = false;
      navigator.serviceWorker.removeEventListener("controllerchange", onControllerChange);
    };
  }, [status.isSupported, status.isControlling, autoReloadOnReady]);

  return status;
}
