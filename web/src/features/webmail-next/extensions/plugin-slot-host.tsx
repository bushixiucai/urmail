import { useContext, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { UNSAFE_NavigationContext } from "react-router-dom";
import { Loader2 } from "lucide-react";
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
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { PluginIcon } from "@/features/workspace/components/plugin-icon";
import { PluginIframeHost } from "./plugin-iframe-host";
import { DeclarativeSlotRenderer } from "./declarative-slot-renderer";

export type PluginUISlotName =
  | "workspace.sidebar.nav@1"
  | "workspace.mail.message.toolbar@1"
  | "workspace.mail.message.banner@1"
  | "workspace.mail.compose.toolbar@1"
  | "workspace.mail.reading.sidebar@1"
  | "workspace.calendar.event.toolbar@1"
  | "workspace.contacts.detail.panel@1"
  | "workspace.tasks.item.action@1"
  | "workspace.notes.editor.toolbar@1"
  | (string & {});

export interface PluginSlotHostProps {
  slot: PluginUISlotName;
  context?: Record<string, unknown>;
  excludeCapabilities?: string[];
  slots?: WorkspaceThemeUISlot[];
  capabilities?: Record<string, string[]>;
  layout?: "rail" | "expanded";
  onItemClick?: () => void;
  onAction?: (action: string, payload?: Record<string, unknown>) => void;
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

function MessageBannerIframeItem({
  item,
  slot,
  title,
  entry,
  context,
  onAction,
}: {
  item: WorkspaceThemeUISlot;
  slot: PluginUISlotName;
  title: string;
  entry: string;
  context?: Record<string, unknown>;
  onAction: (type: string, payload?: unknown) => void;
}) {
  const wrapperRef = useRef<HTMLDivElement | null>(null);
  const [bannerHeight, setBannerHeight] = useState(0);

  useEffect(() => {
    const handleMessage = (event: MessageEvent<unknown>) => {
      const iframeWindow =
        wrapperRef.current?.querySelector("iframe")?.contentWindow;
      if (!iframeWindow || event.source !== iframeWindow) {
        return;
      }
      const data = event.data as {
        channel?: unknown;
        method?: unknown;
        params?: { height?: unknown };
      } | null;
      if (
        !data ||
        typeof data !== "object" ||
        data.channel !== "urmail:plugin-ui-bridge" ||
        data.method !== "resize"
      ) {
        return;
      }
      const nextHeight = Number(data.params?.height);
      if (Number.isFinite(nextHeight)) {
        setBannerHeight(nextHeight > 0 ? nextHeight : 0);
      }
    };

    window.addEventListener("message", handleMessage);
    return () => {
      window.removeEventListener("message", handleMessage);
    };
  }, []);

  return (
    <div
      ref={wrapperRef}
      data-testid={`plugin-slot-banner-wrapper-${item.plugin_id}`}
      className={
        bannerHeight > 0
          ? undefined
          : "h-0 overflow-hidden opacity-0 pointer-events-none"
      }
      aria-hidden={bannerHeight <= 0 || undefined}
    >
      <PluginIframeHost
        pluginId={item.plugin_id}
        entry={entry}
        title={title}
        initialHeight={0}
        context={{
          plugin_id: item.plugin_id,
          slot,
          ...(context ?? {}),
        }}
        onAction={onAction}
      />
    </div>
  );
}

export function PluginSlotHost({
  slot,
  context,
  excludeCapabilities,
  slots: propSlots,
  capabilities: propCapabilities,
  layout = "rail",
  onItemClick,
  onAction,
  className,
}: PluginSlotHostProps) {
  const { t } = useTranslation();
  const navContext = useContext(UNSAFE_NavigationContext);
  const navigate = (to: string) => {
    if (navContext?.navigator) {
      navContext.navigator.push(to);
    } else {
      window.location.assign(to);
    }
  };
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
      return;
    }
    onAction?.(
      type,
      payload && typeof payload === "object" && !Array.isArray(payload)
        ? (payload as Record<string, unknown>)
        : undefined,
    );
  };

  if (slot === "workspace.mail.message.banner@1") {
    const consentedBanners = matchingSlots.filter(
      (item) =>
        !(item.consent_required && item.granted === false) &&
        (item.kind === "declarative" ||
          item.kind === "declarative_rpc" ||
          Boolean(resolveSlotEntry(item))),
    );
    if (consentedBanners.length === 0) {
      return null;
    }
    return (
      <div
        data-testid="plugin-slot-message-banner"
        className={cn("space-y-2 mb-3", className)}
      >
        {consentedBanners.map((item, idx) => {
          if (item.kind === "declarative" || item.kind === "declarative_rpc") {
            return (
              <DeclarativeSlotRenderer
                key={item.id ?? `${item.plugin_id}-banner-${idx}`}
                item={item}
                context={context}
                bannerStyle={
                  workspaceTheme?.extensionLayout?.banner_style ?? "inline"
                }
                onNavigate={navigate}
                onOpenIframe={(targetItem, entryOverride) =>
                  setPanelItem(
                    entryOverride
                      ? { ...targetItem, entry: entryOverride }
                      : targetItem,
                  )
                }
                onConsentRequired={(req, retry) => {
                  setConsentReq(req);
                  setConsentRetry(() => retry);
                }}
              />
            );
          }
          const entry = resolveSlotEntry(item);
          const label = getSlotLabel(item, t);
          return (
            <MessageBannerIframeItem
              key={item.id ?? `${item.plugin_id}-banner-${idx}`}
              item={item}
              slot={slot}
              title={label}
              entry={entry}
              context={context}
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
            if (layout === "expanded") {
              return (
                <button
                  key={key}
                  type="button"
                  data-testid={`plugin-slot-nav-${item.plugin_id}`}
                  onClick={() => {
                    onItemClick?.();
                    void executeSlotAction(item, key);
                  }}
                  title={label}
                  aria-label={label}
                  className="flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
                >
                  <PluginIcon name={item.icon} className="h-4 w-4 shrink-0" />
                  <span className="flex-1 truncate text-left">{label}</span>
                </button>
              );
            }
            return (
              <Tooltip key={key}>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={`plugin-slot-nav-${item.plugin_id}`}
                    onClick={() => {
                      onItemClick?.();
                      void executeSlotAction(item, key);
                    }}
                    aria-label={label}
                    className="flex w-full flex-col items-center justify-center gap-0.5 rounded-md px-1 py-1.5 text-[10px] leading-tight font-medium text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
                  >
                    <PluginIcon name={item.icon} className="h-4 w-4 shrink-0" />
                    <span className="max-w-full truncate text-center">
                      {label}
                    </span>
                  </button>
                </TooltipTrigger>
                <TooltipContent side="right">{label}</TooltipContent>
              </Tooltip>
            );
          }

          if (item.kind === "declarative" || item.kind === "declarative_rpc") {
            return (
              <DeclarativeSlotRenderer
                key={key}
                item={item}
                context={context}
                bannerStyle={
                  workspaceTheme?.extensionLayout?.banner_style ?? "inline"
                }
                onNavigate={navigate}
                onOpenIframe={(targetItem, entryOverride) =>
                  setPanelItem(
                    entryOverride
                      ? { ...targetItem, entry: entryOverride }
                      : targetItem,
                  )
                }
                onConsentRequired={(req, retry) => {
                  setConsentReq(req);
                  setConsentRetry(() => retry);
                }}
              />
            );
          }

          if (
            (slot === "workspace.mail.reading.sidebar@1" ||
              slot === "workspace.contacts.detail.panel@1") &&
            (item.kind === "iframe" ||
              (!item.action?.type && Boolean(resolveSlotEntry(item))))
          ) {
            const entry = resolveSlotEntry(item);
            if (item.consent_required && item.granted === false) {
              return (
                <div
                  key={key}
                  data-testid={`plugin-slot-panel-${item.plugin_id}`}
                  className="w-full rounded-md border border-dashed border-border bg-muted/30 p-3 space-y-2"
                >
                  <div className="flex items-center gap-2 text-xs font-medium text-foreground">
                    <PluginIcon name={item.icon} className="h-3.5 w-3.5 shrink-0" />
                    <span className="truncate">{label}</span>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void executeSlotAction(item, key)}
                    className="h-7 w-full text-xs"
                  >
                    {t("workspace.home.widget_authorize")}
                  </Button>
                </div>
              );
            }
            return (
              <div
                key={key}
                data-testid={`plugin-slot-panel-${item.plugin_id}`}
                className="w-full space-y-2"
              >
                <div className="flex items-center gap-2 text-xs font-medium text-foreground">
                  <PluginIcon name={item.icon} className="h-3.5 w-3.5 shrink-0 text-primary" />
                  <span className="truncate">{label}</span>
                </div>
                {entry && (
                  <PluginIframeHost
                    pluginId={item.plugin_id}
                    entry={entry}
                    title={label}
                    context={{
                      plugin_id: item.plugin_id,
                      slot,
                      ...(context ?? {}),
                    }}
                    onAction={handleFrameAction}
                  />
                )}
              </div>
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
                <PluginIcon name={item.icon} className="h-3.5 w-3.5" />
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
