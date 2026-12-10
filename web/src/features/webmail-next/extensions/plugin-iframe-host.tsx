import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { mailboxRequest } from "@/features/webmail/mailbox-api";
import { request as consoleRequest } from "@/lib/api/client";
import { cn } from "@/lib/utils";

const BRIDGE_CHANNEL = "urmail:plugin-ui-bridge";
const MIN_IFRAME_HEIGHT = 120;
const MAX_IFRAME_HEIGHT = 2400;
const DEFAULT_IFRAME_HEIGHT = 420;
type AllowedRpcMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

const ALLOWED_RPC_METHODS = new Set<AllowedRpcMethod>([
  "GET",
  "POST",
  "PUT",
  "PATCH",
  "DELETE",
]);

function normalizeRpcMethod(raw: unknown): AllowedRpcMethod {
  const upper = typeof raw === "string" ? raw.trim().toUpperCase() : "GET";
  if (ALLOWED_RPC_METHODS.has(upper as AllowedRpcMethod)) {
    return upper as AllowedRpcMethod;
  }
  throw new Error(`Unsupported RPC method: ${upper}`);
}

const KNOWN_THEME_TOKENS = [
  "--um-ground",
  "--um-surface",
  "--um-surface-muted",
  "--um-surface-subtle",
  "--um-surface-inset",
  "--um-border",
  "--um-border-subtle",
  "--um-border-strong",
  "--um-ink",
  "--um-ink-secondary",
  "--um-ink-muted",
  "--um-ink-emphasis",
  "--um-cta",
  "--um-cta-foreground",
  "--brand-primary",
  "--um-color-success",
  "--um-color-warning",
  "--um-color-danger",
  "--um-radius-sm",
  "--um-radius-md",
  "--um-radius-lg",
  "--um-shadow-sm",
  "--um-shadow-md",
  "--um-glass-surface",
  "--um-glass-blur",
  "--um-brand-soft",
  "--um-brand-border",
  "--um-row-hover",
  "--um-row-selected",
  "--um-row-active",
  "--um-font-family",
  "--background",
  "--foreground",
  "--card",
  "--card-foreground",
  "--border",
  "--primary",
  "--primary-foreground",
  "--radius",
  "--ring",
  "--destructive",
];

export interface PluginIframeHostProps {
  pluginId: string;
  entry?: string;
  context?: Record<string, unknown>;
  widgetConfig?: Record<string, unknown>;
  onAction?: (type: string, payload?: unknown) => void | Promise<void>;
  rpcBasePath?: string;
  authMode?: "mailbox" | "console";
  title?: string;
  className?: string;
  initialHeight?: number;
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

function sanitizePluginEntry(entry: string | undefined): string {
  const trimmed = (entry ?? "").trim().replace(/^\/+/, "");
  if (!trimmed) return "index.html";
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) return "index.html";
  const pathOnly = trimmed.split(/[?#]/, 1)[0] ?? "";
  if (pathOnly.split("/").some((segment) => segment === "..")) {
    return "index.html";
  }
  return trimmed;
}

function resolveSafeRpcUrl(base: string, rawPath: unknown): string {
  const normalizedBase = base.replace(/\/+$/, "");
  if (typeof rawPath !== "string") return normalizedBase;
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

function postReply(
  source: MessageEventSource | null,
  payload: { id: string; result?: unknown; error?: { message: string } },
): void {
  if (!source || typeof (source as Window).postMessage !== "function") return;
  (source as Window).postMessage({ channel: BRIDGE_CHANNEL, ...payload }, "*");
}

export function PluginIframeHost({
  pluginId,
  entry = "index.html",
  context,
  widgetConfig,
  onAction,
  rpcBasePath,
  authMode = "mailbox",
  title,
  className,
  initialHeight = DEFAULT_IFRAME_HEIGHT,
}: PluginIframeHostProps) {
  const { t, i18n } = useTranslation();
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const loadTimerRef = useRef<number | null>(null);
  const [height, setHeight] = useState<number>(() =>
    clampHeight(initialHeight),
  );
  const [iframeReady, setIframeReady] = useState(false);

  const contextRef = useRef(context);
  contextRef.current = context;

  const widgetConfigRef = useRef(widgetConfig);
  widgetConfigRef.current = widgetConfig;

  const onActionRef = useRef(onAction);
  onActionRef.current = onAction;

  const rpcBasePathRef = useRef(rpcBasePath);
  rpcBasePathRef.current = rpcBasePath;

  const authModeRef = useRef(authMode);
  authModeRef.current = authMode;

  const pluginIdRef = useRef(pluginId);
  pluginIdRef.current = pluginId;

  const tRef = useRef(t);
  tRef.current = t;

  const localeRef = useRef(i18n?.language || "en");
  localeRef.current = i18n?.language || "en";

  const src = useMemo(() => {
    const cleanEntry = sanitizePluginEntry(entry);
    return `/_plugin-ui/${encodeURIComponent(pluginId)}/${cleanEntry}`;
  }, [pluginId, entry]);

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

  const pushThemeChanged = useCallback(() => {
    const iframeWindow = iframeRef.current?.contentWindow;
    if (!iframeWindow || typeof iframeWindow.postMessage !== "function") {
      return;
    }
    iframeWindow.postMessage(
      {
        channel: BRIDGE_CHANNEL,
        event: "themeChanged",
        theme_mode: getResolvedThemeMode(),
        tokens: collectThemeTokens(),
      },
      "*",
    );
  }, []);

  useEffect(() => {
    pushThemeChanged();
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
      if (!data || typeof data !== "object") return;
      if (data.channel !== BRIDGE_CHANNEL) {
        return;
      }
      if (
        data.method === "ready" ||
        (data as { event?: unknown }).event === "ready"
      ) {
        markIframeReady();
        pushThemeChanged();
        if (typeof data.id === "string" && data.id.length > 0) {
          postReply(event.source, { id: data.id, result: { ok: true } });
        }
        return;
      }
      if (typeof data.id !== "string" || typeof data.method !== "string") {
        return;
      }

      const id = data.id;
      const method = data.method;
      const params =
        data.params && typeof data.params === "object"
          ? (data.params as Record<string, unknown>)
          : {};

      try {
        switch (method) {
          case "rpc": {
            const rpcMethod = normalizeRpcMethod(params.method);
            const base = (
              rpcBasePathRef.current ??
              `/api/v1/mailbox/plugins/${encodeURIComponent(pluginIdRef.current)}/rpc`
            ).replace(/\/+$/, "");
            const targetUrl = resolveSafeRpcUrl(base, params.path);
            const body = rpcMethod === "GET" ? undefined : params.body;
            const doRequest =
              authModeRef.current === "console"
                ? consoleRequest
                : mailboxRequest;
            const result = await doRequest<unknown>(targetUrl, {
              method: rpcMethod,
              body,
            });
            postReply(event.source, { id, result });
            return;
          }

          case "getThemeTokens": {
            postReply(event.source, { id, result: collectThemeTokens() });
            return;
          }

          case "getTranslations": {
            const reqLocale =
              typeof params.locale === "string" && params.locale.trim()
                ? params.locale.trim()
                : localeRef.current || "en";
            const doRequest =
              authModeRef.current === "console"
                ? consoleRequest
                : mailboxRequest;
            const i18nPrefix =
              authModeRef.current === "console"
                ? "/api/v1/console/plugins"
                : "/api/v1/mailbox/plugins";
            const rawMessages = await doRequest<Record<string, string>>(
              `${i18nPrefix}/${encodeURIComponent(pluginIdRef.current)}/i18n/${encodeURIComponent(reqLocale)}`,
              { method: "GET" },
            ).catch(() => ({}));
            const messages =
              rawMessages &&
              typeof rawMessages === "object" &&
              !Array.isArray(rawMessages)
                ? rawMessages
                : {};
            postReply(event.source, {
              id,
              result: {
                locale: reqLocale,
                messages,
              },
            });
            return;
          }

          case "getContext": {
            const baseContext = contextRef.current ?? {};
            const result =
              widgetConfigRef.current !== undefined &&
              !("widgetConfig" in baseContext)
                ? { ...baseContext, widgetConfig: widgetConfigRef.current }
                : baseContext;
            postReply(event.source, { id, result });
            return;
          }

          case "emitAction": {
            const actionType =
              typeof params.type === "string" ? params.type.trim() : "";
            if (!actionType) {
              throw new Error("Missing action type");
            }
            await onActionRef.current?.(actionType, params.payload);
            postReply(event.source, { id, result: { ok: true } });
            return;
          }

          case "resize": {
            const nextHeight = clampHeight(Number(params.height));
            setHeight(nextHeight);
            markIframeReady();
            postReply(event.source, { id, result: { height: nextHeight } });
            return;
          }

          case "notify": {
            const level =
              typeof params.level === "string" ? params.level : "info";
            const messageKey =
              typeof params.messageKey === "string" ? params.messageKey : "";
            const msgParams =
              params.params && typeof params.params === "object"
                ? (params.params as Record<string, unknown>)
                : undefined;
            const translated = messageKey
              ? String(
                  tRef.current(
                    messageKey,
                    msgParams as Record<string, string> | undefined,
                  ) ?? messageKey,
                )
              : "";
            if (translated) {
              if (level === "success") {
                toast.success(translated);
              } else if (level === "warning") {
                toast.warning(translated);
              } else if (level === "error") {
                toast.error(translated);
              } else {
                toast(translated);
              }
            }
            postReply(event.source, { id, result: { ok: true } });
            return;
          }

          default: {
            postReply(event.source, {
              id,
              error: { message: `Unsupported bridge method: ${method}` },
            });
          }
        }
      } catch (err) {
        const message =
          err instanceof Error ? err.message : "Plugin bridge request failed";
        postReply(event.source, { id, error: { message } });
      }
    };

    window.addEventListener("message", handleMessage);
    return () => {
      window.removeEventListener("message", handleMessage);
    };
  }, [markIframeReady]);

  return (
    <div
      className={cn("relative w-full", className)}
      style={{ height: `${height}px` }}
    >
      {!iframeReady && (
        <Skeleton
          aria-hidden="true"
          data-testid={`plugin-iframe-skeleton-${pluginId}`}
          className="absolute inset-0 h-full w-full rounded-md"
        />
      )}
      <iframe
        ref={iframeRef}
        title={title ?? pluginId}
        src={src}
        sandbox="allow-scripts allow-forms"
        referrerPolicy="no-referrer"
        onLoad={handleIframeLoad}
        style={{ height: `${height}px` }}
        className={cn(
          "w-full rounded-md border border-[var(--um-border)] bg-[var(--um-surface)] transition-opacity duration-150",
          iframeReady ? "opacity-100" : "opacity-0",
        )}
        data-testid={`plugin-iframe-${pluginId}`}
      />
    </div>
  );
}
