import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useInRouterContext } from "react-router-dom";
import { Settings } from "lucide-react";
import { defaultRegionRegistry } from "@urmail/sdk";
import { Region } from "@urmail/ui";
import { useOptionalAuth } from "@/app/auth-context";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { cn } from "@/lib/utils";

export function executeWorkspaceFrameAction(
  type: string,
  payload: unknown,
  navigate: (to: string) => void,
): void {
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
    if (
      (target === "/workspace" || target.startsWith("/workspace/")) &&
      !target.startsWith("//")
    ) {
      navigate(target);
    }
    return;
  }
  if (type === "openCompose") {
    const params = new URLSearchParams();
    if (typeof data.to === "string" && data.to) params.set("to", data.to);
    if (typeof data.subject === "string" && data.subject)
      params.set("subject", data.subject);
    if (typeof data.body === "string" && data.body)
      params.set("body", data.body);
    const qs = params.toString();
    navigate(`/workspace/mail/compose${qs ? `?${qs}` : ""}`);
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
        parsed.protocol === "http:" && parsed.origin === window.location.origin;
      if (isSafeHttps || isSameOriginHttp) {
        window.open(parsed.toString(), "_blank", "noopener,noreferrer");
      }
    } catch {
      // Ignore malformed URLs.
    }
    return;
  }
  if (type === "toast") {
    const message = typeof data.message === "string" ? data.message : undefined;
    if (message) {
      if (data.level === "error") toast.error(message);
      else if (data.level === "warning") toast.warning(message);
      else toast.success(message);
    }
  }
}

export const PLUGIN_UI_BRIDGE_CHANNEL = "urmail:plugin-ui-bridge";
const DEFAULT_APP_SLOT = "workspace.app@1";
const DEFAULT_APP_ENTRY = "index.html";
const DEFAULT_SANDBOX = "allow-scripts allow-forms";
const SAFE_SANDBOX_TOKENS = new Set([
  "allow-scripts",
  "allow-forms",
  "allow-popups",
  "allow-downloads",
]);
const MIN_IFRAME_HEIGHT = 120;
const MAX_IFRAME_HEIGHT = 2400;
const DEFAULT_IFRAME_HEIGHT = 640;

type AllowedRpcMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

const ALLOWED_RPC_METHODS = new Set<AllowedRpcMethod>([
  "GET",
  "POST",
  "PUT",
  "PATCH",
  "DELETE",
]);

const KNOWN_THEME_TOKENS = [
  "--background",
  "--foreground",
  "--card",
  "--card-foreground",
  "--popover",
  "--popover-foreground",
  "--primary",
  "--primary-foreground",
  "--secondary",
  "--secondary-foreground",
  "--muted",
  "--muted-foreground",
  "--accent",
  "--accent-foreground",
  "--destructive",
  "--destructive-foreground",
  "--border",
  "--input",
  "--ring",
  "--radius",
  "--um-ground",
  "--um-surface",
  "--um-surface-muted",
  "--um-border",
  "--um-ink",
  "--um-ink-secondary",
  "--um-ink-muted",
  "--um-cta",
  "--um-cta-foreground",
  "--um-radius-sm",
  "--um-radius-md",
  "--um-radius-lg",
  "--um-font-family",
  "--brand-primary",
];

export interface WorkspaceAppSlotInfo {
  slot?: string;
  id?: string;
  entry?: string;
  path?: string;
  iframe_url?: string;
  title?: string;
  title_key?: string;
  icon?: string;
  ui_role?: string;
  render_mode?: string;
  sandbox?: string | string[];
}

export interface WorkspaceAppFrameProps {
  pluginId: string;
  entry?: string;
  slots?: WorkspaceAppSlotInfo[];
  slot?: string;
  tab?: string;
  renderMode?: string;
  title?: string;
  mailboxEmail?: string;
  grantedScopes?: string[];
  onAction?: (type: string, payload?: unknown) => void | Promise<void>;
  className?: string;
  initialHeight?: number;
  fillHeight?: boolean;
  borderless?: boolean;
}

interface IncomingBridgeMessage {
  channel?: unknown;
  id?: unknown;
  method?: unknown;
  params?: unknown;
}

function clampHeight(height: number): number {
  if (!Number.isFinite(height)) return DEFAULT_IFRAME_HEIGHT;
  return Math.min(
    MAX_IFRAME_HEIGHT,
    Math.max(MIN_IFRAME_HEIGHT, Math.round(height)),
  );
}

function sanitizeEntryPath(raw: string | undefined): string {
  const trimmed = (raw ?? "")
    .trim()
    .replace(/^\/+/, "")
    .replace(/^ui\/+/, "");
  if (!trimmed) return DEFAULT_APP_ENTRY;
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) return DEFAULT_APP_ENTRY;
  const pathOnly = trimmed.split(/[?#]/, 1)[0] ?? "";
  if (pathOnly.split("/").some((segment) => segment === "..")) {
    return DEFAULT_APP_ENTRY;
  }
  return trimmed;
}

export function resolveWorkspaceAppSandbox(
  slots?: WorkspaceAppSlotInfo[],
  slotName: string = DEFAULT_APP_SLOT,
): string {
  const matchedSlot = slots?.find(
    (item) => item.slot === slotName || item.id === slotName,
  );
  const raw = matchedSlot?.sandbox;
  if (!raw) return DEFAULT_SANDBOX;
  const tokens = (Array.isArray(raw) ? raw : raw.split(/\s+/))
    .map((token) => token.trim())
    .filter((token) => SAFE_SANDBOX_TOKENS.has(token));
  return tokens.length > 0
    ? Array.from(new Set(tokens)).join(" ")
    : DEFAULT_SANDBOX;
}

export function resolveWorkspaceAppEntry(
  entry?: string,
  slots?: WorkspaceAppSlotInfo[],
  slotName: string = DEFAULT_APP_SLOT,
): string {
  if (entry && entry.trim()) {
    return sanitizeEntryPath(entry);
  }
  const matchedSlot = slots?.find(
    (item) => item.slot === slotName || item.id === slotName,
  );
  const slotEntry = matchedSlot?.entry ?? matchedSlot?.path;
  if (slotEntry && slotEntry.trim()) {
    return sanitizeEntryPath(slotEntry);
  }
  return DEFAULT_APP_ENTRY;
}

function hasIframeAppEntry(
  entry?: string,
  slots?: WorkspaceAppSlotInfo[],
  slotName: string = DEFAULT_APP_SLOT,
  renderMode?: string,
): boolean {
  if (renderMode === "esm") {
    return false;
  }
  if (entry && entry.trim()) {
    return true;
  }
  if (Array.isArray(slots)) {
    const matchedSlot = slots.find(
      (item) => item.slot === slotName || item.id === slotName,
    );
    if (matchedSlot) {
      if (matchedSlot.render_mode === "esm") {
        return false;
      }
      return Boolean(
        matchedSlot.entry?.trim() ||
        matchedSlot.path?.trim() ||
        matchedSlot.iframe_url?.trim(),
      );
    }
    return slots.some(
      (item) =>
        item.render_mode !== "esm" &&
        Boolean(
          item.entry?.trim() || item.path?.trim() || item.iframe_url?.trim(),
        ),
    );
  }
  return false;
}

function normalizeRpcMethod(raw: unknown): AllowedRpcMethod {
  const upper = typeof raw === "string" ? raw.trim().toUpperCase() : "GET";
  if (ALLOWED_RPC_METHODS.has(upper as AllowedRpcMethod)) {
    return upper as AllowedRpcMethod;
  }
  throw new Error(`Unsupported RPC method: ${upper}`);
}

function resolveSafeRpcUrl(base: string, rawPath: unknown): string {
  const normalizedBase = base.replace(/\/+$/, "");
  if (rawPath === undefined || rawPath === null) return normalizedBase;
  if (typeof rawPath !== "string") {
    throw new Error("Invalid plugin RPC path");
  }
  const trimmed = rawPath.trim();
  if (!trimmed) return normalizedBase;
  if (
    trimmed.startsWith("//") ||
    trimmed.includes("\\") ||
    /[\x00-\x1f\x7f]/.test(trimmed) ||
    /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)
  ) {
    throw new Error("Invalid plugin RPC path");
  }
  const clean = trimmed.replace(/^\/+/, "");
  const pathOnly = clean.split(/[?#]/, 1)[0] ?? "";
  for (const seg of pathOnly.split("/")) {
    let decoded = seg;
    for (let i = 0; i < 3; i++) {
      if (decoded === ".." || decoded.includes("/") || decoded.includes("\\")) {
        throw new Error("Invalid plugin RPC path");
      }
      try {
        const next = decodeURIComponent(decoded);
        if (next === decoded) break;
        decoded = next;
      } catch {
        throw new Error("Invalid plugin RPC path");
      }
    }
    if (decoded === ".." || decoded.includes("/") || decoded.includes("\\")) {
      throw new Error("Invalid plugin RPC path");
    }
  }
  const target = clean ? `${normalizedBase}/${clean}` : normalizedBase;
  const resolved = new URL(target, window.location.origin);
  if (
    resolved.origin !== window.location.origin ||
    (resolved.pathname !== normalizedBase &&
      !resolved.pathname.startsWith(`${normalizedBase}/`))
  ) {
    throw new Error("Invalid plugin RPC path");
  }
  return `${resolved.pathname}${resolved.search}`;
}

function collectThemeTokens(): Record<string, string> {
  const tokens: Record<string, string> = {};
  if (typeof document === "undefined") return tokens;
  const root = document.documentElement;
  const computed =
    typeof getComputedStyle === "function" ? getComputedStyle(root) : null;

  if (computed) {
    for (let i = 0; i < computed.length; i += 1) {
      const prop = computed.item(i);
      if (prop && prop.startsWith("--")) {
        const val = computed.getPropertyValue(prop).trim();
        if (val) tokens[prop] = val;
      }
    }
    for (const prop of KNOWN_THEME_TOKENS) {
      if (!(prop in tokens)) {
        const val = computed.getPropertyValue(prop).trim();
        if (val) tokens[prop] = val;
      }
    }
  }

  for (let i = 0; i < root.style.length; i += 1) {
    const prop = root.style.item(i);
    if (prop && prop.startsWith("--")) {
      const val = root.style.getPropertyValue(prop).trim();
      if (val) tokens[prop] = val;
    }
  }

  return tokens;
}

function getResolvedThemeMode(): "light" | "dark" {
  if (typeof document === "undefined") return "light";
  return document.documentElement.classList.contains("dark") ? "dark" : "light";
}

function postBridgeReply(
  source: MessageEventSource | null,
  payload: {
    channel: string;
    id: string;
    result?: unknown;
    error?: { message: string };
  },
): void {
  if (!source || typeof (source as Window).postMessage !== "function") return;
  (source as Window).postMessage(payload, "*");
}

export function WorkspaceAppFrame({
  pluginId,
  entry,
  slots,
  slot = DEFAULT_APP_SLOT,
  tab,
  renderMode,
  title,
  mailboxEmail,
  grantedScopes = [],
  onAction,
  className,
  initialHeight = DEFAULT_IFRAME_HEIGHT,
  fillHeight = false,
  borderless = false,
}: WorkspaceAppFrameProps) {
  const { t, i18n } = useTranslation();
  const auth = useOptionalAuth();
  const inRouter = useInRouterContext();
  useSyncExternalStore(
    defaultRegionRegistry.subscribe,
    defaultRegionRegistry.getVersion,
    defaultRegionRegistry.getVersion,
  );
  const regionName = `workspace.app.${pluginId}`;
  const regionContext = useMemo(
    () => ({ pluginId, tab: tab ?? slot }),
    [pluginId, tab, slot],
  );
  const regionItems = defaultRegionRegistry.getItemsForRegion(
    regionName,
    regionContext,
  );
  const hasIframe = hasIframeAppEntry(entry, slots, slot, renderMode);
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const loadTimerRef = useRef<number | null>(null);
  const [height, setHeight] = useState<number>(() =>
    clampHeight(initialHeight),
  );
  const [iframeReady, setIframeReady] = useState(false);

  const resolvedEmail =
    mailboxEmail ?? auth?.user?.email ?? getMailboxAddress() ?? "";
  const resolvedLocale = i18n?.language || "en";

  const latestRef = useRef({
    pluginId,
    slot,
    mailboxEmail: resolvedEmail,
    locale: resolvedLocale,
    grantedScopes,
    onAction,
    t,
  });
  latestRef.current = {
    pluginId,
    slot,
    mailboxEmail: resolvedEmail,
    locale: resolvedLocale,
    grantedScopes,
    onAction,
    t,
  };

  const src = useMemo(() => {
    const entryPath = resolveWorkspaceAppEntry(entry, slots, slot);
    return `/_plugin-ui/${encodeURIComponent(pluginId)}/${entryPath}`;
  }, [pluginId, entry, slots, slot]);

  useEffect(() => {
    setIframeReady(false);
    if (loadTimerRef.current !== null) {
      window.clearTimeout(loadTimerRef.current);
      loadTimerRef.current = null;
    }
    return () => {
      if (loadTimerRef.current !== null) {
        window.clearTimeout(loadTimerRef.current);
        loadTimerRef.current = null;
      }
    };
  }, [src]);

  const markIframeReady = useCallback(() => {
    if (loadTimerRef.current !== null) {
      window.clearTimeout(loadTimerRef.current);
      loadTimerRef.current = null;
    }
    setIframeReady(true);
  }, []);

  const sandboxAttr = useMemo(
    () => resolveWorkspaceAppSandbox(slots, slot),
    [slots, slot],
  );

  const pushThemeChanged = useCallback(() => {
    const iframeWindow = iframeRef.current?.contentWindow;
    if (!iframeWindow || typeof iframeWindow.postMessage !== "function") {
      return;
    }
    iframeWindow.postMessage(
      {
        channel: PLUGIN_UI_BRIDGE_CHANNEL,
        event: "themeChanged",
        theme_mode: getResolvedThemeMode(),
        tokens: collectThemeTokens(),
      },
      "*",
    );
  }, []);

  useEffect(() => {
    if (
      typeof document === "undefined" ||
      typeof MutationObserver === "undefined"
    ) {
      return;
    }
    let rafId = 0;
    const schedulePush = () => {
      if (rafId) {
        cancelAnimationFrame(rafId);
      }
      rafId = requestAnimationFrame(() => {
        rafId = 0;
        pushThemeChanged();
      });
    };

    const rootObserver = new MutationObserver(() => {
      schedulePush();
    });
    rootObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class", "style", "data-urmail-skin"],
    });

    const headObserver = new MutationObserver((mutations) => {
      const isThemeStyleEl = (el: Element | null) =>
        el?.id === "urmail-theme-tokens" || el?.id === "urmail-brand-theme";
      const hasThemeStyleDescendant = (el: Element) =>
        Boolean(el.querySelector("#urmail-theme-tokens, #urmail-brand-theme"));
      const touchesThemeTokens = mutations.some((mutation) => {
        const targetEl =
          mutation.target instanceof Element
            ? mutation.target
            : mutation.target.parentElement;
        if (isThemeStyleEl(targetEl)) {
          return true;
        }
        for (const node of mutation.addedNodes) {
          if (
            node instanceof Element &&
            (isThemeStyleEl(node) || hasThemeStyleDescendant(node))
          ) {
            return true;
          }
        }
        for (const node of mutation.removedNodes) {
          if (
            node instanceof Element &&
            (isThemeStyleEl(node) || hasThemeStyleDescendant(node))
          ) {
            return true;
          }
        }
        return false;
      });
      if (touchesThemeTokens) {
        schedulePush();
      }
    });
    if (document.head) {
      headObserver.observe(document.head, {
        childList: true,
        subtree: true,
        characterData: true,
      });
    }

    return () => {
      rootObserver.disconnect();
      headObserver.disconnect();
      if (rafId) {
        cancelAnimationFrame(rafId);
      }
    };
  }, [pushThemeChanged]);

  const handleIframeLoad = useCallback(() => {
    pushThemeChanged();
    if (loadTimerRef.current !== null) {
      window.clearTimeout(loadTimerRef.current);
    }
    loadTimerRef.current = window.setTimeout(() => {
      loadTimerRef.current = null;
      setIframeReady(true);
    }, 400);
  }, [pushThemeChanged]);

  useEffect(() => {
    const handleMessage = async (event: MessageEvent<unknown>) => {
      const iframeWindow = iframeRef.current?.contentWindow;
      if (
        !iframeWindow ||
        event.source !== iframeWindow ||
        event.origin !== "null"
      ) {
        return;
      }

      const data = event.data as IncomingBridgeMessage | null | undefined;
      if (!data || typeof data !== "object" || Array.isArray(data)) {
        return;
      }
      if (data.channel !== PLUGIN_UI_BRIDGE_CHANNEL) {
        return;
      }
      if (
        data.method === "ready" ||
        (data as { event?: unknown }).event === "ready"
      ) {
        markIframeReady();
        if (typeof data.id === "string" && data.id.length > 0) {
          postBridgeReply(event.source, {
            channel: PLUGIN_UI_BRIDGE_CHANNEL,
            id: data.id,
            result: { ok: true },
          });
        }
        return;
      }
      if (
        typeof data.id !== "string" ||
        data.id.length === 0 ||
        typeof data.method !== "string" ||
        data.method.length === 0
      ) {
        return;
      }

      const id = data.id;
      const method = data.method;
      const params =
        data.params &&
        typeof data.params === "object" &&
        !Array.isArray(data.params)
          ? (data.params as Record<string, unknown>)
          : {};

      const current = latestRef.current;

      try {
        switch (method) {
          case "rpc": {
            const rpcMethod = normalizeRpcMethod(params.method);
            const base = `/api/v1/mailbox/plugins/${encodeURIComponent(current.pluginId)}/rpc`;
            const targetUrl = resolveSafeRpcUrl(base, params.path);
            const body = rpcMethod === "GET" ? undefined : params.body;
            const result = await mailboxRequest<unknown>(targetUrl, {
              method: rpcMethod,
              body,
            });
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result,
            });
            return;
          }

          case "getThemeTokens": {
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result: collectThemeTokens(),
            });
            return;
          }

          case "getTranslations": {
            const reqLocale =
              typeof params.locale === "string" && params.locale.trim()
                ? params.locale.trim()
                : current.locale || "en";
            const rawMessages = await mailboxRequest<Record<string, string>>(
              `/api/v1/mailbox/plugins/${encodeURIComponent(current.pluginId)}/i18n/${encodeURIComponent(reqLocale)}`,
              { method: "GET" },
            ).catch(() => ({}));
            const messages =
              rawMessages &&
              typeof rawMessages === "object" &&
              !Array.isArray(rawMessages)
                ? rawMessages
                : {};
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result: {
                locale: reqLocale,
                messages,
              },
            });
            return;
          }

          case "getContext": {
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result: {
                mailbox_email: current.mailboxEmail,
                locale: current.locale,
                theme_mode: getResolvedThemeMode(),
                granted_scopes: current.grantedScopes,
                plugin_id: current.pluginId,
                slot: current.slot,
              },
            });
            return;
          }

          case "resize": {
            const nextHeight = clampHeight(Number(params.height));
            setHeight(nextHeight);
            markIframeReady();
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result: { height: nextHeight },
            });
            return;
          }

          case "notify": {
            const level =
              typeof params.level === "string" ? params.level : "info";
            const messageKey =
              typeof params.messageKey === "string" ? params.messageKey : "";
            const rawMessage =
              typeof params.message === "string" ? params.message : "";
            const msgParams =
              params.params &&
              typeof params.params === "object" &&
              !Array.isArray(params.params)
                ? (params.params as Record<string, unknown>)
                : undefined;

            const text = messageKey
              ? String(
                  current.t(
                    messageKey,
                    msgParams as Record<string, string> | undefined,
                  ) ?? messageKey,
                )
              : rawMessage;

            if (text) {
              if (level === "success") {
                toast.success(text);
              } else if (level === "warning") {
                toast.warning(text);
              } else if (level === "error") {
                toast.error(text);
              } else {
                toast(text);
              }
            }
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result: { ok: true },
            });
            return;
          }

          case "emitAction": {
            const actionType =
              typeof params.type === "string" ? params.type.trim() : "";
            if (!actionType) {
              throw new Error("Missing action type");
            }
            await current.onAction?.(actionType, params.payload);
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result: { ok: true },
            });
            return;
          }

          default: {
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              error: { message: `Unsupported bridge method: ${method}` },
            });
          }
        }
      } catch (err) {
        const message =
          err instanceof Error ? err.message : "Plugin bridge request failed";
        postBridgeReply(event.source, {
          channel: PLUGIN_UI_BRIDGE_CHANNEL,
          id,
          error: { message },
        });
      }
    };

    window.addEventListener("message", handleMessage);
    return () => {
      window.removeEventListener("message", handleMessage);
    };
  }, [markIframeReady]);

  if (regionItems.length > 0) {
    return (
      <Region
        name={regionName}
        context={regionContext}
        namespaceFilter={`plugin:${pluginId}`}
        className={cn(
          fillHeight ? "w-full h-full min-h-[600px] flex-1" : "w-full",
          className,
        )}
      />
    );
  }

  if (!hasIframe) {
    const settingsHref = `/workspace/settings?tab=${encodeURIComponent(`plugin:${pluginId}`)}`;
    return (
      <div
        className={cn(
          "flex items-center justify-center p-6",
          fillHeight ? "w-full h-full min-h-[400px] flex-1" : "w-full",
          className,
        )}
      >
        <Card className="w-full max-w-md border-border">
          <CardHeader>
            <CardTitle className="text-base">{title ?? pluginId}</CardTitle>
            <CardDescription>
              {t("workspace.apps.no_standalone_ui", {
                defaultValue:
                  "This app does not provide a standalone workspace view. Configure it in plugin settings.",
              })}
            </CardDescription>
          </CardHeader>
          <CardFooter className="justify-end">
            <Button asChild size="sm" variant="outline">
              {inRouter ? (
                <Link to={settingsHref}>
                  <Settings className="mr-1.5 h-4 w-4" />
                  {t("workspace.apps.open_settings", {
                    defaultValue: "Open Plugin Settings",
                  })}
                </Link>
              ) : (
                <a href={settingsHref}>
                  <Settings className="mr-1.5 h-4 w-4" />
                  {t("workspace.apps.open_settings", {
                    defaultValue: "Open Plugin Settings",
                  })}
                </a>
              )}
            </Button>
          </CardFooter>
        </Card>
      </div>
    );
  }

  return (
    <div
      className={cn(
        "relative",
        fillHeight ? "w-full h-full min-h-[600px] flex-1" : "w-full",
        className,
      )}
      style={fillHeight ? undefined : { height: `${height}px` }}
    >
      {!iframeReady && (
        <Skeleton
          aria-hidden="true"
          data-testid={`workspace-app-iframe-skeleton-${pluginId}`}
          className={cn(
            "absolute inset-0 h-full w-full",
            borderless ? "rounded-none" : "rounded-lg",
          )}
        />
      )}
      <iframe
        ref={iframeRef}
        title={title ?? pluginId}
        src={src}
        sandbox={sandboxAttr}
        referrerPolicy="no-referrer"
        onLoad={handleIframeLoad}
        style={fillHeight ? undefined : { height: `${height}px` }}
        className={cn(
          "w-full transition-opacity duration-150",
          fillHeight && "h-full min-h-[600px]",
          iframeReady ? "opacity-100" : "opacity-0",
          borderless
            ? "border-0 bg-transparent rounded-none"
            : "rounded-lg border border-border bg-card",
        )}
        data-testid={`workspace-app-iframe-${pluginId}`}
      />
    </div>
  );
}
