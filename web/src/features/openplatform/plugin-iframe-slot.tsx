import { useEffect, useRef } from "react";

interface PluginIframeSlotProps {
  pluginId: string;
  iframeUrl: string;
  title: string;
  tenantId?: number;
}

export function PluginIframeSlot({
  pluginId,
  iframeUrl,
  title,
  tenantId,
}: PluginIframeSlotProps) {
  const iframeRef = useRef<HTMLIFrameElement | null>(null);

  useEffect(() => {
    const iframe = iframeRef.current;
    if (!iframe) return;

    const sendContext = () => {
      const win = iframe.contentWindow;
      if (!win) return;
      try {
        const targetOrigin = new URL(iframeUrl, window.location.href).origin;
        const styles = getComputedStyle(document.documentElement);
        win.postMessage(
          {
            type: "urmail:plugin-context",
            plugin_id: pluginId,
            tenant_id: tenantId,
            theme: {
              background: styles.getPropertyValue("--background").trim(),
              foreground: styles.getPropertyValue("--foreground").trim(),
              primary: styles.getPropertyValue("--primary").trim(),
            },
          },
          targetOrigin,
        );
      } catch {
        // Ignore invalid URL
      }
    };

    iframe.addEventListener("load", sendContext);
    return () => {
      iframe.removeEventListener("load", sendContext);
    };
  }, [iframeUrl, pluginId, tenantId]);

  return (
    <iframe
      ref={iframeRef}
      src={iframeUrl}
      title={title}
      sandbox="allow-scripts allow-forms"
      referrerPolicy="no-referrer"
      className="w-full h-96 rounded-md border bg-background"
    />
  );
}
