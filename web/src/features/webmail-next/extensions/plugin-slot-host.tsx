import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { Blocks, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import {
  extractPluginConsentRequired,
  PluginConsentDialog,
  type PluginConsentRequest,
} from "@/features/workspace/apps/plugin-consent-dialog";
import {
  useWorkspaceTheme,
  type WorkspaceThemeUISlot,
} from "@/features/workspace/workspace-shell";
import { cn } from "@/lib/utils";
import { PluginIframeHost } from "./plugin-iframe-host";

export type PluginUISlotName =
  | "workspace.sidebar.nav@1"
  | "workspace.mail.message.toolbar@1"
  | "workspace.mail.message.banner@1"
  | "workspace.mail.compose.toolbar@1"
  | (string & {});

export interface PluginSlotHostProps {
  slot: PluginUISlotName;
  context?: Record<string, unknown>;
  excludeCapabilities?: string[];
  slots?: WorkspaceThemeUISlot[];
  capabilities?: Record<string, string[]>;
  className?: string;
}

function resolveSlotEntry(item: WorkspaceThemeUISlot): string {
  return (
    item.action?.entry ??
    item.action?.iframe_url ??
    item.entry ??
    item.path ??
    item.iframe_url ??
    ""
  ).trim();
}

function getSlotLabel(
  item: WorkspaceThemeUISlot,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const key = item.label_key ?? item.title_key ?? item.action?.title_key;
  const fallback =
    item.label ??
    item.title ??
    item.action?.title ??
    item.plugin_id;
  if (key) {
    return String(t(key, { defaultValue: fallback }));
  }
  return fallback;
}

function resolvePluginCapabilities(
  pluginId: string,
  capabilitiesMap: Record<string, string[]> | undefined,
): string[] {
  if (!capabilitiesMap) return [];
  const caps: string[] = [];
  for (const [cap, pluginIds] of Object.entries(capabilitiesMap)) {
    if (Array.isArray(pluginIds) && pluginIds.includes(pluginId)) {
      caps.push(cap);
    }
  }
  return caps;
}

export function PluginSlotHost({
  slot,
  context,
  excludeCapabilities,
  slots: propSlots,
  capabilities: propCapabilities,
  className,
}: PluginSlotHostProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const workspaceTheme = useWorkspaceTheme();

  const [panelItem, setPanelItem] = useState<WorkspaceThemeUISlot | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [consentReq, setConsentReq] = useState<PluginConsentRequest | null>(
    null,
  );
  const [consentRetry, setConsentRetry] = useState<
    (() => void | Promise<void>) | undefined
  >(undefined);

  const rawSlots = propSlots ?? workspaceTheme?.uiSlots ?? [];
  const capabilitiesMap = propCapabilities ?? workspaceTheme?.capabilities;

  const matchingSlots = useMemo(() => {
    const excluded = new Set(excludeCapabilities ?? []);
    return rawSlots.filter((item) => {
      if (item.slot !== slot) return false;
      if (excluded.size > 0) {
        const pluginCaps = resolvePluginCapabilities(
          item.plugin_id,
          capabilitiesMap,
        );
        if (pluginCaps.some((cap) => excluded.has(cap))) {
          return false;
        }
      }
      return true;
    });
  }, [rawSlots, slot, excludeCapabilities, capabilitiesMap]);

  if (matchingSlots.length === 0) {
    return null;
  }

  const executeSlotAction = async (item: WorkspaceThemeUISlot, key: string) => {
    if (item.consent_required && item.granted === false) {
      setConsentReq({
        pluginId: item.plugin_id,
        pluginName: getSlotLabel(item, t),
      });
      setConsentRetry(() => () => {
        workspaceTheme?.reloadThemeBootstrap();
      });
      return;
    }

    const actionType = item.action?.type;
    if (actionType === "open_route" && typeof item.action?.route === "string") {
      const target = item.action.route.trim();
      if (target.startsWith("/")) {
        navigate(target);
      }
      return;
    }

    if (actionType === "call_plugin_rpc") {
      const method = (item.action?.method ?? "POST").toUpperCase();
      const rawPath = (item.action?.path ?? "/").replace(/^\/+/, "");
      const url = rawPath
        ? `/api/v1/mailbox/plugins/${encodeURIComponent(item.plugin_id)}/rpc/${rawPath}`
        : `/api/v1/mailbox/plugins/${encodeURIComponent(item.plugin_id)}/rpc`;
      setBusyKey(key);
      try {
        await mailboxRequest<unknown>(url, {
          method: method as "GET" | "POST" | "PUT" | "PATCH" | "DELETE",
          body:
            method === "GET"
              ? undefined
              : { ...(item.action?.body as Record<string, unknown> | undefined), context },
        });
        toast.success(getSlotLabel(item, t));
      } catch (err) {
        const consent = extractPluginConsentRequired(err, {
          pluginId: item.plugin_id,
          pluginName: getSlotLabel(item, t),
        });
        if (consent) {
          setConsentReq(consent);
          setConsentRetry(() => () => executeSlotAction(item, key));
          return;
        }
        toast.error(
          err instanceof Error ? err.message : t("error.INTERNAL_ERROR"),
        );
      } finally {
        setBusyKey(null);
      }
      return;
    }

    const entry = resolveSlotEntry(item);
    if (entry) {
      setPanelItem(item);
      return;
    }

    if (slot === "workspace.sidebar.nav@1") {
      navigate(`/workspace/apps/${encodeURIComponent(item.plugin_id)}`);
    }
  };

  const handleFrameAction = (type: string, payload?: unknown) => {
    const data =
      payload && typeof payload === "object"
        ? (payload as Record<string, unknown>)
        : {};
    if (type === "navigate") {
      const target =
        typeof data.to === "string"
          ? data.to
          : typeof data.path === "string"
            ? data.path
            : typeof payload === "string"
              ? payload
              : "";
      if (target.startsWith("/")) {
        setPanelItem(null);
        navigate(target);
      }
      return;
    }
    if (type === "open_url") {
      const rawUrl =
        typeof data.url === "string"
          ? data.url.trim()
          : typeof payload === "string"
            ? payload.trim()
            : "";
      if (!rawUrl) return;
      try {
        const parsed = new URL(rawUrl, window.location.origin);
        const isSafeHttps = parsed.protocol === "https:";
        const isSameOriginHttp =
          parsed.protocol === "http:" &&
          parsed.origin === window.location.origin;
        if (isSafeHttps || isSameOriginHttp) {
          window.open(parsed.toString(), "_blank", "noopener,noreferrer");
        }
      } catch {
        // Ignore malformed URLs.
      }
      return;
    }
    if (type === "close") {
      setPanelItem(null);
    }
  };

  if (slot === "workspace.mail.message.banner@1") {
    return (
      <div
        data-testid="plugin-slot-message-banner"
        className={cn("space-y-2 mb-3", className)}
      >
        {matchingSlots.map((item, idx) => {
          const entry = resolveSlotEntry(item);
          const label = getSlotLabel(item, t);
          if (!entry) return null;
          return (
            <PluginIframeHost
              key={item.id ?? `${item.plugin_id}-banner-${idx}`}
              pluginId={item.plugin_id}
              entry={entry}
              title={label}
              initialHeight={140}
              context={{
                plugin_id: item.plugin_id,
                slot,
                ...(context ?? {}),
              }}
              onAction={handleFrameAction}
            />
          );
        })}
        <PluginConsentDialog
          request={consentReq}
          onClose={() => {
            setConsentReq(null);
            setConsentRetry(undefined);
          }}
          onGranted={consentRetry}
        />
      </div>
    );
  }

  return (
    <>
      <div
        data-testid={`plugin-slot-${slot}`}
        className={cn(
          slot === "workspace.sidebar.nav@1"
            ? "flex flex-col items-center gap-1 w-full"
            : "inline-flex flex-wrap items-center gap-1",
          className,
        )}
      >
        {matchingSlots.map((item, idx) => {
          const key = item.id ?? `${item.plugin_id}-${slot}-${idx}`;
          const label = getSlotLabel(item, t);
          const isBusy = busyKey === key;

          if (slot === "workspace.sidebar.nav@1") {
            return (
              <button
                key={key}
                type="button"
                data-testid={`plugin-slot-nav-${item.plugin_id}`}
                onClick={() => void executeSlotAction(item, key)}
                title={label}
                aria-label={label}
                className="flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[10px] leading-tight font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
              >
                <span className="flex h-5 w-5 items-center justify-center rounded bg-primary/10 text-[10px] font-semibold text-primary">
                  {label.charAt(0).toUpperCase()}
                </span>
                <span className="max-w-full truncate text-center">{label}</span>
              </button>
            );
          }

          return (
            <Button
              key={key}
              type="button"
              variant="ghost"
              size="sm"
              disabled={isBusy}
              data-testid={`plugin-slot-btn-${item.plugin_id}`}
              onClick={() => void executeSlotAction(item, key)}
              title={label}
              className="h-auto flex items-center gap-1.5 px-2.5 py-1.5 rounded-md text-xs font-medium text-muted-foreground hover:text-foreground hover:bg-muted transition-colors"
            >
              {isBusy ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Blocks className="h-3.5 w-3.5" />
              )}
              <span>{label}</span>
            </Button>
          );
        })}
      </div>

      <Dialog
        open={Boolean(panelItem)}
        onOpenChange={(open) => {
          if (!open) setPanelItem(null);
        }}
      >
        <DialogContent className="max-w-2xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>
              {panelItem ? getSlotLabel(panelItem, t) : ""}
            </DialogTitle>
          </DialogHeader>
          {panelItem && (
            <PluginIframeHost
              pluginId={panelItem.plugin_id}
              entry={resolveSlotEntry(panelItem)}
              title={getSlotLabel(panelItem, t)}
              context={{
                plugin_id: panelItem.plugin_id,
                slot,
                ...(context ?? {}),
              }}
              onAction={handleFrameAction}
            />
          )}
        </DialogContent>
      </Dialog>

      <PluginConsentDialog
        request={consentReq}
        onClose={() => {
          setConsentReq(null);
          setConsentRetry(undefined);
        }}
        onGranted={consentRetry}
      />
    </>
  );
}
