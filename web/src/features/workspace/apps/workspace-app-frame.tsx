import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useInRouterContext } from "react-router-dom";
import { Settings } from "lucide-react";
import { useOptionalAuth } from "@/app/auth-context";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import {
  getMailboxAddress,
  mailboxRequest,
} from "@/features/webmail/mailbox-api";
import { vellumCard } from "@/features/workspace/components/vellum";
import {
  BridgeError,
  callBridgeData,
  composerQueryFromParams,
  createBridgeRateLimiter,
  hasFrameUserActivation,
  messagePathFromParams,
  parseBridgeDataParams,
  type BridgeDataRequest,
} from "./workspace-bridge-data";
import { cn } from "@/lib/utils";

/**
 * Returns the normalized in-app path for an iframe-requested `navigate`, or null.
 * The check runs on the URL-normalized pathname: "/workspace/../console" and
 * "/workspace/%2e%2e/console" resolve to "/console" and must not pass a plain
 * prefix test, and backslashes / control characters never reach the router.
 */
export function workspaceNavigationTarget(target: string): string | null {
  if (!target || target.length > 2048 || target.startsWith("//")) return null;
  // eslint-disable-next-line no-control-regex
  if (/[\\\u0000-\u001f\u007f]/.test(target)) return null;
  let url: URL;
  try {
    url = new URL(target, "https://workspace.invalid");
  } catch {
    return null;
  }
  if (url.origin !== "https://workspace.invalid") return null;
  const path = url.pathname;
  if (path !== "/workspace" && !path.startsWith("/workspace/")) return null;
  return `${path}${url.search}${url.hash}`;
}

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
    const safe = workspaceNavigationTarget(target);
    if (safe) navigate(safe);
    return;
  }
  if (type === "openCompose" || type === "openComposer") {
    // Prefills a draft only; the user always reviews and sends it themselves.
    const qs = composerQueryFromParams(data).toString();
    navigate(`/workspace/mail/compose${qs ? `?${qs}` : ""}`);
    return;
  }
  if (type === "openMessage") {
    const path = messagePathFromParams(data);
    if (path) navigate(path);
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
/** Reported to iframe apps through the bridge for protocol compatibility. */
const BRIDGE_APP_SLOT = "workspace.app@1";
const DEFAULT_APP_ENTRY = "index.html";
const DEFAULT_SANDBOX = "allow-scripts allow-forms";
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

export interface WorkspaceAppFrameProps {
  pluginId: string;
  entry?: string;
  tab?: string;
  renderMode?: string;
  title?: string;
  mailboxEmail?: string;
  grantedScopes?: string[];
  actionContext?: object;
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

export function resolveWorkspaceAppEntry(entry?: string): string {
  if (entry && entry.trim()) {
    return sanitizeEntryPath(entry);
  }
  return DEFAULT_APP_ENTRY;
}

function hasIframeAppEntry(entry?: string, renderMode?: string): boolean {
  if (renderMode === "esm") {
    return false;
  }
  return Boolean(entry && entry.trim());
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
    [...trimmed].some(
      (character) => character < " " || character === "\u007f",
    ) ||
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
    error?: { message: string; code?: string };
  },
): void {
  if (!source || typeof (source as Window).postMessage !== "function") return;
  (source as Window).postMessage(payload, "*");
}

export function WorkspaceAppFrame({
  pluginId,
  entry,
  tab,
  renderMode,
  title,
  mailboxEmail,
  grantedScopes = [],
  actionContext,
  onAction,
  className,
  initialHeight = DEFAULT_IFRAME_HEIGHT,
  fillHeight = false,
  borderless = false,
}: WorkspaceAppFrameProps) {
  const { t, i18n } = useTranslation();
  const auth = useOptionalAuth();
  const inRouter = useInRouterContext();
  const hasIframe = hasIframeAppEntry(entry, renderMode);
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const loadTimerRef = useRef<number | null>(null);
  const [height, setHeight] = useState<number>(() =>
    clampHeight(initialHeight),
  );
  const [iframeReady, setIframeReady] = useState(false);
  const rateLimiterRef = useRef(createBridgeRateLimiter());
  const focusGestureAtRef = useRef(0);
  const confirmResolverRef = useRef<((ok: boolean) => void) | null>(null);
  const [confirmRequest, setConfirmRequest] =
    useState<BridgeDataRequest | null>(null);
  const [oauthLink, setOAuthLink] = useState<{
    pluginId: string;
    url: URL;
  } | null>(null);

  const resolvedEmail =
    mailboxEmail ?? auth?.user?.email ?? getMailboxAddress() ?? "";
  const resolvedLocale = i18n?.language || "en";

  const latestRef = useRef({
    pluginId,
    mailboxEmail: resolvedEmail,
    locale: resolvedLocale,
    actionContext,
    tab,
    grantedScopes,
    onAction,
    t,
  });
  latestRef.current = {
    pluginId,
    mailboxEmail: resolvedEmail,
    locale: resolvedLocale,
    actionContext,
    tab,
    grantedScopes,
    onAction,
    t,
  };

  const src = useMemo(() => {
    const entryPath = resolveWorkspaceAppEntry(entry);
    return `/_plugin-ui/${encodeURIComponent(pluginId)}/${entryPath}`;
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

  const requestWriteConfirm = useCallback((request: BridgeDataRequest) => {
    // A newer request supersedes (declines) one that is still open.
    confirmResolverRef.current?.(false);
    return new Promise<boolean>((resolve) => {
      confirmResolverRef.current = resolve;
      setConfirmRequest(request);
    });
  }, []);

  const settleConfirm = useCallback((ok: boolean) => {
    const resolve = confirmResolverRef.current;
    confirmResolverRef.current = null;
    setConfirmRequest(null);
    resolve?.(ok);
  }, []);

  useEffect(
    () => () => {
      confirmResolverRef.current?.(false);
      confirmResolverRef.current = null;
    },
    [],
  );

  // Fallback for browsers without `navigator.userActivation`: a click inside
  // the iframe moves focus there, which blurs the host window.
  useEffect(() => {
    const onBlur = () => {
      if (document.activeElement === iframeRef.current) {
        focusGestureAtRef.current = Date.now();
      }
    };
    window.addEventListener("blur", onBlur);
    return () => window.removeEventListener("blur", onBlur);
  }, []);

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
                ...(current.tab && { tab: current.tab }),
                ...(current.actionContext && {
                  action_context: current.actionContext,
                }),
                plugin_id: current.pluginId,
                slot: BRIDGE_APP_SLOT,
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

          case "data.query":
          case "data.write": {
            const mode = method === "data.write" ? "write" : "query";
            const request = parseBridgeDataParams(params);
            if (!rateLimiterRef.current.take(mode)) {
              throw new BridgeError("RATE_LIMITED", "Too many bridge requests");
            }
            if (
              mode === "write" &&
              !hasFrameUserActivation(
                iframeRef.current,
                focusGestureAtRef.current,
              )
            ) {
              throw new BridgeError(
                "USER_ACTIVATION_REQUIRED",
                "data.write requires a recent user gesture",
              );
            }
            const result = await callBridgeData({
              pluginId: current.pluginId,
              request,
              mode,
              confirm: requestWriteConfirm,
            });
            postBridgeReply(event.source, {
              channel: PLUGIN_UI_BRIDGE_CHANNEL,
              id,
              result,
            });
            return;
          }

          case "openMessage":
          case "openComposer":
          case "navigate": {
            await current.onAction?.(method, params);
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
            if (actionType === "oauth.authorize") {
              const url = new URL(
                String(
                  (params.payload as { url?: string } | undefined)?.url ?? "",
                ),
              );
              if (url.protocol !== "https:" || url.username || url.password)
                throw new Error("Invalid authorization URL");
              setOAuthLink({ pluginId: current.pluginId, url });
            } else {
              await current.onAction?.(actionType, params.payload);
            }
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
        const code =
          err &&
          typeof err === "object" &&
          typeof (err as BridgeError).code === "string"
            ? (err as BridgeError).code
            : undefined;
        postBridgeReply(event.source, {
          channel: PLUGIN_UI_BRIDGE_CHANNEL,
          id,
          error: code ? { message, code } : { message },
        });
      }
    };

    window.addEventListener("message", handleMessage);
    return () => {
      window.removeEventListener("message", handleMessage);
    };
  }, [markIframeReady, requestWriteConfirm]);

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
        <div className={cn(vellumCard, "w-full max-w-md p-5")}>
          <div className="space-y-1.5">
            <h2 className="text-base font-semibold tracking-[-0.01em] text-[var(--um-ink)]">
              {title ?? pluginId}
            </h2>
            <p className="text-sm text-[var(--um-ink-secondary)]">
              {t("workspace.apps.no_standalone_ui", {
                defaultValue:
                  "This app does not provide a standalone workspace view. Configure it in plugin settings.",
              })}
            </p>
          </div>
          <div className="mt-5 flex justify-end border-t border-[var(--um-border)] pt-4">
            <Button
              asChild
              size="sm"
              variant="outline"
              className="h-[34px] rounded-lg border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 text-[13px] font-medium text-[var(--um-ink)] hover:bg-[var(--um-surface-subtle)]"
            >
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
          </div>
        </div>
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
      {oauthLink?.pluginId === pluginId && (
        <a
          href={oauthLink.url.href}
          target="_blank"
          rel="noopener noreferrer"
          referrerPolicy="no-referrer"
          onClick={() => setOAuthLink(null)}
          className="mb-3 inline-flex rounded-lg border border-[var(--um-border-strong)] bg-[var(--um-surface)] px-3 py-2 text-sm font-medium text-[var(--um-ink)] underline underline-offset-4"
        >
          {t("workspace.apps.continue_oauth", { host: oauthLink.url.host })}
        </a>
      )}
      {!iframeReady && (
        <Skeleton
          aria-hidden="true"
          data-testid={`workspace-app-iframe-skeleton-${pluginId}`}
          className={cn(
            "absolute inset-0 h-full w-full",
            borderless ? "rounded-none" : "rounded-xl",
          )}
        />
      )}
      <iframe
        ref={iframeRef}
        title={title ?? pluginId}
        src={src}
        sandbox={DEFAULT_SANDBOX}
        referrerPolicy="no-referrer"
        onLoad={handleIframeLoad}
        style={fillHeight ? undefined : { height: `${height}px` }}
        className={cn(
          "w-full transition-opacity duration-150",
          fillHeight && "h-full min-h-[600px]",
          iframeReady ? "opacity-100" : "opacity-0",
          borderless
            ? "border-0 bg-transparent rounded-none"
            : "rounded-xl border border-[var(--um-border)] bg-[var(--um-surface)] shadow-[var(--um-shadow-card)]",
        )}
        data-testid={`workspace-app-iframe-${pluginId}`}
      />
      <ConfirmDialog
        open={confirmRequest !== null}
        onOpenChange={(open) => {
          if (!open) settleConfirm(false);
        }}
        title={t("workspace.apps.bridge_confirm.title", {
          defaultValue: "Confirm change",
        })}
        description={t("workspace.apps.bridge_confirm.description", {
          app: title ?? pluginId,
          op: confirmRequest?.op ?? "",
          defaultValue:
            "{{app}} wants to run “{{op}}”, which deletes or changes data in bulk. Continue?",
        })}
        confirmLabel={t("workspace.apps.bridge_confirm.confirm", {
          defaultValue: "Continue",
        })}
        cancelLabel={t("workspace.apps.bridge_confirm.cancel", {
          defaultValue: "Cancel",
        })}
        destructive
        onConfirm={() => settleConfirm(true)}
      />
    </div>
  );
}
