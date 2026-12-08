/**
 * @urmail/theme-sdk — Zero-dependency SDK for urMail Webmail themes,
 * capability invocation, plugin iframe bridge hosting, and fatal boot fallback.
 *
 * Licensed under the Apache License, Version 2.0.
 */

export const THEME_PLUGIN_UI_BRIDGE_CHANNEL = "urmail:plugin-ui-bridge" as const;

export type PluginNotifyLevel = "info" | "success" | "warning" | "error";

export type AllowedHttpMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

const ALLOWED_HTTP_METHODS = new Set<AllowedHttpMethod>([
  "GET",
  "POST",
  "PUT",
  "PATCH",
  "DELETE",
]);

const MIN_IFRAME_HEIGHT = 120;
const MAX_IFRAME_HEIGHT = 2400;
const DEFAULT_IFRAME_HEIGHT = 420;

export interface DeclarativeUISlotAction {
  type: "open_iframe_panel" | "call_plugin_rpc" | "open_route" | string;
  entry?: string;
  iframe_url?: string;
  title_key?: string;
  title?: string;
  method?: string;
  path?: string;
  body?: unknown;
  route?: string;
  [key: string]: unknown;
}

export interface DeclarativeUISlot {
  plugin_id: string;
  id?: string;
  slot: string;
  kind?: string;
  label_key?: string;
  label?: string;
  title_key?: string;
  title?: string;
  icon?: string;
  iframe_url?: string;
  entry?: string;
  path?: string;
  sandbox?: string[];
  action?: DeclarativeUISlotAction;
  visible_when?: Record<string, unknown>;
}

export type ThemeTokensPayload =
  | { light: Record<string, string>; dark: Record<string, string> }
  | Record<string, string>;

export interface ThemeStyleVariation {
  id: string;
  name: string;
  name_i18n?: Record<string, string>;
  description?: string;
  tokens: {
    light?: Record<string, string>;
    dark?: Record<string, string>;
    [key: string]: unknown;
  };
  default_options?: Record<string, unknown>;
  swatches?: string[];
}

export interface ThemeTokenBinding {
  css_var?: string;
  light?: string;
  dark?: string;
  unit?: string;
}

export interface ThemeBootstrapTheme {
  id: string;
  theme_type: "skin" | "app" | string;
  version: string;
  tokens?: ThemeTokensPayload;
  style_variations?: ThemeStyleVariation[];
  token_bindings?: Record<string, ThemeTokenBinding>;
  config?: Record<string, unknown>;
  default_options?: Record<string, unknown>;
  fallback: boolean;
  csp_header: string;
  warning_untested?: boolean;
}

export interface ThemeBootstrapPayload {
  theme: ThemeBootstrapTheme;
  identity?: Record<string, unknown>;
  options?: Record<string, unknown>;
  user_choice?: Record<string, unknown>;
  user_preferences?: Record<string, unknown>;
  ui_slots: DeclarativeUISlot[];
  capabilities: Record<string, string[]>;
}

export interface BootstrapThemeOptions {
  /** Base origin/prefix prepended to `/api/v1/mailbox/theme/bootstrap`. */
  baseUrl?: string;
  /** Optional mailbox bearer token. */
  token?: string;
  /** Additional request headers. */
  headers?: Record<string, string>;
  /** Force built-in Vellum fallback (`?fallback_theme=1`). */
  fallbackTheme?: boolean;
  /** Preview a specific theme ID (`?preview_theme=...`). */
  previewTheme?: string;
  /** Optional AbortSignal. */
  signal?: AbortSignal;
  /** Optional custom fetch implementation. */
  fetchImpl?: typeof fetch;
}

export interface CapabilityClientOptions {
  /** Base origin/prefix prepended to capability API paths. */
  baseUrl?: string;
  /** Optional mailbox bearer token. */
  token?: string;
  /** Additional request headers. */
  headers?: Record<string, string>;
  /** Optional custom fetch implementation. */
  fetchImpl?: typeof fetch;
}

export interface CapabilityRequestInit {
  query?: Record<string, string>;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

export interface CapabilityClient {
  readonly capability: string;
  readonly provider?: string;
  request<T = unknown>(
    method: string,
    path: string,
    body?: unknown,
    init?: CapabilityRequestInit,
  ): Promise<T>;
  get<T = unknown>(
    path: string,
    query?: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<T>;
  post<T = unknown>(
    path: string,
    body?: unknown,
    query?: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<T>;
  put<T = unknown>(
    path: string,
    body?: unknown,
    query?: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<T>;
  patch<T = unknown>(
    path: string,
    body?: unknown,
    query?: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<T>;
  delete<T = unknown>(
    path: string,
    query?: Record<string, string>,
    signal?: AbortSignal,
  ): Promise<T>;
}

export interface PluginBridgeHostOptions {
  pluginId: string;
  /** Base URL path for RPC forwarding (default: `/api/v1/mailbox/plugins/:pluginId/rpc`). */
  rpcBasePath?: string;
  /** Custom RPC handler; falls back to fetch against `rpcBasePath` when omitted. */
  onRpc?: (
    method: AllowedHttpMethod,
    path: string,
    body?: unknown,
  ) => unknown | Promise<unknown>;
  /** Returns active CSS custom properties for the plugin UI iframe. */
  getThemeTokens?: () =>
    | Record<string, string>
    | Promise<Record<string, string>>;
  /** Returns minimal context for the active plugin slot. */
  getContext?: () =>
    | Record<string, unknown>
    | Promise<Record<string, unknown>>;
  /** Handles `emitAction` calls from the plugin UI iframe. */
  onAction?: (type: string, payload?: unknown) => void | Promise<void>;
  /** Handles `resize` requests from the plugin UI iframe. */
  onResize?: (height: number) => number | void | Promise<number | void>;
  /** Handles `notify` requests from the plugin UI iframe. */
  onNotify?: (
    level: PluginNotifyLevel,
    messageKey: string,
    params?: Record<string, unknown>,
  ) => void | Promise<void>;
  /** Base origin/prefix for default fetch-based RPC. */
  baseUrl?: string;
  /** Optional mailbox bearer token for default fetch-based RPC. */
  token?: string;
  /** Optional custom fetch implementation for default RPC. */
  fetchImpl?: typeof fetch;
  /** Target origin passed to `postMessage` replies (default: `"*"`). */
  targetOrigin?: string;
}

export interface PluginBridgeHost {
  destroy(): void;
}

export interface ThemeFatalFallbackOptions {
  /** Custom window object (defaults to global `window`). */
  targetWindow?: Window;
  /** Optional hook invoked right before redirecting to `?fallback_theme=1`. */
  onFallback?: (reason: unknown) => void;
}

interface IncomingBridgeMessage {
  channel?: unknown;
  id?: unknown;
  method?: unknown;
  params?: unknown;
}

function normalizeHttpMethod(raw: unknown): AllowedHttpMethod {
  const upper = typeof raw === "string" ? raw.trim().toUpperCase() : "GET";
  if (ALLOWED_HTTP_METHODS.has(upper as AllowedHttpMethod)) {
    return upper as AllowedHttpMethod;
  }
  throw new Error(`Unsupported HTTP method: ${upper}`);
}

function sanitizeRelativePath(rawPath: unknown): string {
  if (typeof rawPath !== "string") return "";
  const trimmed = rawPath.trim();
  if (!trimmed) return "";
  if (trimmed.startsWith("//") || /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) {
    throw new Error("Invalid relative API path");
  }
  const clean = trimmed.replace(/^\/+/, "");
  const pathOnly = clean.split(/[?#]/, 1)[0] ?? "";
  if (pathOnly.split("/").some((segment) => segment === "..")) {
    throw new Error("Invalid relative API path");
  }
  return clean;
}

function joinBaseUrl(baseUrl: string | undefined, path: string): string {
  const cleanBase = (baseUrl ?? "").replace(/\/+$/, "");
  return cleanBase ? `${cleanBase}${path}` : path;
}

function resolveFetch(fetchImpl?: typeof fetch): typeof fetch {
  if (fetchImpl) return fetchImpl;
  if (typeof globalThis.fetch === "function") {
    return globalThis.fetch.bind(globalThis);
  }
  throw new Error("fetch API is unavailable in this environment");
}

async function parseJsonResponse<T>(res: Response): Promise<T> {
  const contentType = res.headers.get("content-type") ?? "";
  const isJson = contentType.includes("application/json");
  if (!res.ok) {
    let message = `HTTP ${res.status}`;
    let code: string | undefined;
    if (isJson) {
      const payload = (await res.json().catch(() => null)) as {
        error?: { code?: string; message?: string };
        message?: string;
      } | null;
      code = payload?.error?.code;
      message = payload?.error?.message || payload?.message || code || message;
    } else {
      const text = await res.text().catch(() => "");
      if (text.trim()) message = text.trim();
    }
    const err = new Error(message) as Error & {
      status?: number;
      code?: string;
    };
    err.status = res.status;
    if (code) err.code = code;
    throw err;
  }
  if (res.status === 204) {
    return undefined as T;
  }
  if (isJson) {
    return (await res.json()) as T;
  }
  const text = await res.text();
  if (!text) return undefined as T;
  try {
    return JSON.parse(text) as T;
  } catch {
    return text as unknown as T;
  }
}

function collectDocumentThemeTokens(): Record<string, string> {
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

function clampIframeHeight(height: number): number {
  if (!Number.isFinite(height)) return DEFAULT_IFRAME_HEIGHT;
  return Math.min(
    MAX_IFRAME_HEIGHT,
    Math.max(MIN_IFRAME_HEIGHT, Math.round(height)),
  );
}

/**
 * Fetches `/api/v1/mailbox/theme/bootstrap` for the active mailbox session,
 * preserving `?fallback_theme=1` and `?preview_theme=<id>` query flags.
 */
export async function bootstrapTheme(
  options: BootstrapThemeOptions = {},
): Promise<ThemeBootstrapPayload> {
  const doFetch = resolveFetch(options.fetchImpl);
  const query = new URLSearchParams();

  const currentSearch =
    typeof window !== "undefined" && window.location?.search
      ? new URLSearchParams(window.location.search)
      : null;

  const fallback =
    options.fallbackTheme !== undefined
      ? options.fallbackTheme
      : currentSearch?.get("fallback_theme") === "1";
  if (fallback) {
    query.set("fallback_theme", "1");
  }

  const previewTheme =
    options.previewTheme !== undefined
      ? options.previewTheme.trim()
      : (currentSearch?.get("preview_theme") ?? "").trim();
  if (previewTheme) {
    query.set("preview_theme", previewTheme);
  }

  const qs = query.toString();
  const path = qs
    ? `/api/v1/mailbox/theme/bootstrap?${qs}`
    : "/api/v1/mailbox/theme/bootstrap";
  const url = joinBaseUrl(options.baseUrl, path);

  const headers: Record<string, string> = {
    Accept: "application/json",
    ...(options.headers ?? {}),
  };
  if (options.token && !headers.Authorization) {
    headers.Authorization = `Bearer ${options.token}`;
  }

  const res = await doFetch(url, {
    method: "GET",
    credentials: "include",
    headers,
    signal: options.signal,
  });
  const data = await parseJsonResponse<Partial<ThemeBootstrapPayload>>(res);
  return {
    theme: data.theme ?? {
      id: "builtin-vellum",
      theme_type: "skin",
      version: "1.0.0",
      tokens: {},
      config: {},
      fallback: true,
      csp_header: "",
    },
    ...(data.identity !== undefined ? { identity: data.identity } : {}),
    ...(data.options !== undefined ? { options: data.options } : {}),
    ...(data.user_choice !== undefined ? { user_choice: data.user_choice } : {}),
    ...(data.user_preferences !== undefined
      ? { user_preferences: data.user_preferences }
      : {}),
    ui_slots: Array.isArray(data.ui_slots) ? data.ui_slots : [],
    capabilities:
      data.capabilities && typeof data.capabilities === "object"
        ? data.capabilities
        : {},
  };
}

/**
 * Creates a typed client for calling plugin capability endpoints routed via
 * `/api/v1/mailbox/capabilities/${encodeURIComponent(capability)}/...`.
 */
export function createCapabilityClient(
  capability: string,
  provider?: string,
  options: CapabilityClientOptions = {},
): CapabilityClient {
  const trimmedCap = capability.trim();
  if (!trimmedCap) {
    throw new Error("Capability name is required");
  }
  const trimmedProvider = provider?.trim() || undefined;
  const basePath = `/api/v1/mailbox/capabilities/${encodeURIComponent(trimmedCap)}`;

  const invoke = async <T = unknown>(
    method: string,
    path: string,
    body?: unknown,
    init: CapabilityRequestInit = {},
  ): Promise<T> => {
    const doFetch = resolveFetch(options.fetchImpl);
    const normalizedMethod = normalizeHttpMethod(method);
    const cleanPath = sanitizeRelativePath(path);

    const [rawSubpath, inlineQuery] = cleanPath.split("?", 2);
    const pathPart = rawSubpath ? `${basePath}/${rawSubpath}` : `${basePath}/`;

    const query = new URLSearchParams(inlineQuery ?? "");
    if (trimmedProvider) {
      query.set("provider", trimmedProvider);
    }
    if (init.query) {
      for (const [k, v] of Object.entries(init.query)) {
        query.set(k, v);
      }
    }
    const qs = query.toString();
    const fullPath = qs ? `${pathPart}?${qs}` : pathPart;
    const url = joinBaseUrl(options.baseUrl, fullPath);

    const headers: Record<string, string> = {
      Accept: "application/json",
      ...(options.headers ?? {}),
      ...(init.headers ?? {}),
    };
    if (options.token && !headers.Authorization) {
      headers.Authorization = `Bearer ${options.token}`;
    }

    let serializedBody: BodyInit | undefined;
    if (normalizedMethod !== "GET" && body !== undefined) {
      if (
        typeof body === "string" ||
        body instanceof Blob ||
        body instanceof FormData ||
        body instanceof URLSearchParams ||
        body instanceof ArrayBuffer
      ) {
        serializedBody = body;
      } else {
        if (!headers["Content-Type"]) {
          headers["Content-Type"] = "application/json";
        }
        serializedBody = JSON.stringify(body);
      }
    }

    const res = await doFetch(url, {
      method: normalizedMethod,
      credentials: "include",
      headers,
      body: serializedBody,
      signal: init.signal,
    });
    return parseJsonResponse<T>(res);
  };

  return {
    capability: trimmedCap,
    provider: trimmedProvider,
    request: invoke,
    get<T = unknown>(
      path: string,
      query?: Record<string, string>,
      signal?: AbortSignal,
    ): Promise<T> {
      return invoke<T>("GET", path, undefined, { query, signal });
    },
    post<T = unknown>(
      path: string,
      body?: unknown,
      query?: Record<string, string>,
      signal?: AbortSignal,
    ): Promise<T> {
      return invoke<T>("POST", path, body, { query, signal });
    },
    put<T = unknown>(
      path: string,
      body?: unknown,
      query?: Record<string, string>,
      signal?: AbortSignal,
    ): Promise<T> {
      return invoke<T>("PUT", path, body, { query, signal });
    },
    patch<T = unknown>(
      path: string,
      body?: unknown,
      query?: Record<string, string>,
      signal?: AbortSignal,
    ): Promise<T> {
      return invoke<T>("PATCH", path, body, { query, signal });
    },
    delete<T = unknown>(
      path: string,
      query?: Record<string, string>,
      signal?: AbortSignal,
    ): Promise<T> {
      return invoke<T>("DELETE", path, undefined, { query, signal });
    },
  };
}

/**
 * Registers a host-side `postMessage` dispatcher for an opaque-origin plugin UI
 * iframe (`@urmail/plugin-ui-sdk`), handling `rpc`, `getThemeTokens`,
 * `getContext`, `emitAction`, `resize`, and `notify`.
 */
export function createPluginBridgeHost(
  iframe: HTMLIFrameElement | null | (() => HTMLIFrameElement | null),
  options: PluginBridgeHostOptions,
): PluginBridgeHost {
  const targetOrigin = options.targetOrigin ?? "*";
  let destroyed = false;

  const resolveIframe = (): HTMLIFrameElement | null =>
    typeof iframe === "function" ? iframe() : iframe;

  const postReply = (
    source: MessageEventSource | null,
    payload: { id: string; result?: unknown; error?: { message: string } },
  ): void => {
    if (!source || typeof (source as Window).postMessage !== "function") return;
    (source as Window).postMessage(
      { channel: THEME_PLUGIN_UI_BRIDGE_CHANNEL, ...payload },
      targetOrigin,
    );
  };

  const pushThemeChanged = (): void => {
    const iframeEl = resolveIframe();
    const iframeWindow = iframeEl?.contentWindow;
    if (!iframeWindow || typeof iframeWindow.postMessage !== "function") return;
    const themeMode =
      typeof document !== "undefined" &&
      document.documentElement.classList.contains("dark")
        ? "dark"
        : "light";
    Promise.resolve(
      options.getThemeTokens
        ? options.getThemeTokens()
        : collectDocumentThemeTokens(),
    )
      .then((tokens) => {
        if (destroyed) return;
        iframeWindow.postMessage(
          {
            channel: THEME_PLUGIN_UI_BRIDGE_CHANNEL,
            event: "themeChanged",
            theme_mode: themeMode,
            tokens,
          },
          targetOrigin,
        );
      })
      .catch(() => {
        // Ignore token collection errors.
      });
  };

  const handleMessage = async (event: MessageEvent<unknown>): Promise<void> => {
    if (destroyed) return;
    const iframeEl = resolveIframe();
    const iframeWindow = iframeEl?.contentWindow;
    if (!iframeWindow || event.source !== iframeWindow) {
      return;
    }

    const data = event.data as IncomingBridgeMessage | null | undefined;
    if (!data || typeof data !== "object") return;
    if (
      data.channel !== undefined &&
      data.channel !== THEME_PLUGIN_UI_BRIDGE_CHANNEL
    ) {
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
          const rpcMethod = normalizeHttpMethod(params.method);
          const cleanPath = sanitizeRelativePath(params.path);
          const body = rpcMethod === "GET" ? undefined : params.body;
          if (options.onRpc) {
            const result = await options.onRpc(rpcMethod, cleanPath, body);
            postReply(event.source, { id, result });
            return;
          }
          const doFetch = resolveFetch(options.fetchImpl);
          const base = (
            options.rpcBasePath ??
            `/api/v1/mailbox/plugins/${encodeURIComponent(options.pluginId)}/rpc`
          ).replace(/\/+$/, "");
          const targetPath = cleanPath ? `${base}/${cleanPath}` : base;
          const url = joinBaseUrl(options.baseUrl, targetPath);
          const headers: Record<string, string> = {
            Accept: "application/json",
          };
          if (options.token) {
            headers.Authorization = `Bearer ${options.token}`;
          }
          let serializedBody: BodyInit | undefined;
          if (body !== undefined) {
            headers["Content-Type"] = "application/json";
            serializedBody = JSON.stringify(body);
          }
          const res = await doFetch(url, {
            method: rpcMethod,
            credentials: "include",
            headers,
            body: serializedBody,
          });
          const result = await parseJsonResponse<unknown>(res);
          postReply(event.source, { id, result });
          return;
        }

        case "getThemeTokens": {
          const tokens = options.getThemeTokens
            ? await options.getThemeTokens()
            : collectDocumentThemeTokens();
          postReply(event.source, { id, result: tokens });
          return;
        }

        case "getContext": {
          const ctx = options.getContext ? await options.getContext() : {};
          postReply(event.source, { id, result: ctx });
          return;
        }

        case "emitAction": {
          const actionType =
            typeof params.type === "string" ? params.type.trim() : "";
          if (!actionType) {
            throw new Error("Missing action type");
          }
          await options.onAction?.(actionType, params.payload);
          postReply(event.source, { id, result: { ok: true } });
          return;
        }

        case "resize": {
          const clamped = clampIframeHeight(Number(params.height));
          let finalHeight = clamped;
          if (options.onResize) {
            const override = await options.onResize(clamped);
            if (typeof override === "number" && Number.isFinite(override)) {
              finalHeight = clampIframeHeight(override);
            }
          } else if (iframeEl) {
            iframeEl.style.height = `${clamped}px`;
          }
          postReply(event.source, { id, result: { height: finalHeight } });
          return;
        }

        case "notify": {
          const rawLevel =
            typeof params.level === "string" ? params.level : "info";
          const level: PluginNotifyLevel =
            rawLevel === "success" ||
            rawLevel === "warning" ||
            rawLevel === "error"
              ? rawLevel
              : "info";
          const messageKey =
            typeof params.messageKey === "string" ? params.messageKey : "";
          const msgParams =
            params.params && typeof params.params === "object"
              ? (params.params as Record<string, unknown>)
              : undefined;
          await options.onNotify?.(level, messageKey, msgParams);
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

  let rootObserver: MutationObserver | null = null;
  let rafId = 0;

  if (typeof window !== "undefined") {
    window.addEventListener("message", handleMessage);
  }
  if (
    typeof document !== "undefined" &&
    typeof MutationObserver !== "undefined"
  ) {
    const schedulePush = () => {
      if (rafId) cancelAnimationFrame(rafId);
      rafId = requestAnimationFrame(() => {
        rafId = 0;
        pushThemeChanged();
      });
    };
    rootObserver = new MutationObserver(schedulePush);
    rootObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class", "style", "data-urmail-skin"],
    });
  }

  return {
    destroy(): void {
      if (destroyed) return;
      destroyed = true;
      if (typeof window !== "undefined") {
        window.removeEventListener("message", handleMessage);
      }
      if (rootObserver) {
        rootObserver.disconnect();
        rootObserver = null;
      }
      if (rafId && typeof cancelAnimationFrame === "function") {
        cancelAnimationFrame(rafId);
        rafId = 0;
      }
    },
  };
}

/**
 * Registers global `error` and `unhandledrejection` listeners that redirect the
 * browser to `?fallback_theme=1` if a custom App theme encounters a fatal crash
 * during boot. Returns a cleanup function to unregister the listeners.
 */
export function installThemeFatalFallback(
  options: ThemeFatalFallbackOptions = {},
): () => void {
  const win =
    options.targetWindow ?? (typeof window !== "undefined" ? window : null);
  if (!win) {
    return () => {};
  }

  let triggered = false;

  const triggerFallback = (reason: unknown): void => {
    if (triggered) return;
    try {
      const url = new URL(win.location.href);
      if (url.searchParams.get("fallback_theme") === "1") {
        return;
      }
      triggered = true;
      options.onFallback?.(reason);
      url.searchParams.set("fallback_theme", "1");
      if (typeof win.location.replace === "function") {
        win.location.replace(url.toString());
      } else {
        win.location.href = url.toString();
      }
    } catch {
      triggered = true;
      options.onFallback?.(reason);
      if (typeof win.location.assign === "function") {
        win.location.assign("?fallback_theme=1");
      }
    }
  };

  const onError = (event: ErrorEvent): void => {
    triggerFallback(event.error ?? event.message ?? event);
  };

  const onUnhandledRejection = (event: PromiseRejectionEvent): void => {
    triggerFallback(event.reason ?? event);
  };

  win.addEventListener("error", onError);
  win.addEventListener("unhandledrejection", onUnhandledRejection);

  return () => {
    win.removeEventListener("error", onError);
    win.removeEventListener("unhandledrejection", onUnhandledRejection);
  };
}
