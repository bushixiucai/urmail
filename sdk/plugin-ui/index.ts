/**
 * @urmail/plugin-ui-sdk — Zero-dependency postMessage Bridge client for
 * opaque-origin sandboxed plugin UI iframes.
 *
 * Licensed under the Apache License, Version 2.0.
 */

export const PLUGIN_UI_BRIDGE_CHANNEL = "urmail:plugin-ui-bridge" as const;

export type PluginNotifyLevel = "info" | "success" | "warning" | "error";

export type WorkspaceSlotID =
  | "workspace.app@1"
  | "workspace.sidebar.nav@1"
  | "workspace.mail.message.toolbar@1"
  | "workspace.mail.message.banner@1"
  | "workspace.mail.compose.toolbar@1"
  | "workspace.settings.nav@1"
  | "console.plugin.settings@1";

export type PluginUIContext = Record<string, unknown>;

export interface WorkspaceContext {
  plugin_id: string;
  slot: WorkspaceSlotID | (string & {});
  mailbox_email: string;
  locale: string;
  theme_mode: "light" | "dark" | (string & {});
  granted_scopes: string[];
  [key: string]: unknown;
}

export type PluginBridgeMethod =
  | "rpc"
  | "getThemeTokens"
  | "getContext"
  | "getTranslations"
  | "emitAction"
  | "resize"
  | "notify";

export interface PluginTranslationsPayload {
  locale: string;
  messages: Record<string, string>;
}

export type PluginTranslator = (
  key: string,
  fallback?: string,
  params?: Record<string, unknown>,
) => string;

export interface PluginUIBridgeError {
  code?: string;
  message: string;
}

export interface PluginUIBridgeRequest {
  channel?: string;
  id: string;
  method: PluginBridgeMethod;
  params?: Record<string, unknown>;
}

export interface PluginUIBridgeResponse<T = unknown> {
  id: string;
  result?: T;
  error?: PluginUIBridgeError | string;
}

export interface PluginUIBridgeOptions {
  /** Request timeout in milliseconds (default: 15000). */
  timeoutMs?: number;
  /** Target origin for window.parent.postMessage (default: "*"). */
  targetOrigin?: string;
  /** Optional custom target window (defaults to window.parent). */
  targetWindow?: Pick<Window, "postMessage">;
}

export interface ThemeChangedPayload {
  theme_mode: "light" | "dark" | (string & {});
  tokens: Record<string, string>;
}

export interface PluginBridgeHostOptionsLike {
  /** Optional callback invoked when the host pushes a `themeChanged` event. */
  onThemeChanged?: (payload: ThemeChangedPayload) => void;
}

export interface PluginUIBridge {
  rpc<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
  getThemeTokens(): Promise<Record<string, string>>;
  getContext<T extends PluginUIContext = PluginUIContext>(): Promise<T>;
  getLocale(): Promise<string>;
  getTranslations(locale?: string): Promise<PluginTranslationsPayload>;
  emitAction(type: string, payload?: unknown): Promise<void>;
  resize(height: number): Promise<void>;
  notify(
    level: PluginNotifyLevel,
    messageKey: string,
    params?: Record<string, unknown>,
  ): Promise<void>;
  onThemeChanged(cb: (payload: ThemeChangedPayload) => void): () => void;
  syncThemeTokens(): Promise<Record<string, string>>;
  destroy(): void;
}

interface PendingCall {
  resolve: (value: unknown) => void;
  reject: (reason: Error) => void;
  timer: ReturnType<typeof setTimeout> | null;
}

const DEFAULT_TIMEOUT_MS = 15_000;

const SEMANTIC_FALLBACK_MAP: Array<[string, string]> = [
  ["--background", "--vellum-ground"],
  ["--card", "--vellum-surface"],
  ["--foreground", "--vellum-ink"],
  ["--primary-foreground", "--vellum-cta-foreground"],
  ["--border", "--vellum-border"],
  ["--muted", "--vellum-surface-muted"],
  ["--surface-muted", "--vellum-surface-muted"],
  ["--muted-foreground", "--vellum-ink-muted"],
  ["--accent", "--vellum-surface-muted"],
  ["--radius", "--vellum-radius-md"],
  ["--vellum-radius-sm", "--radius"],
  ["--vellum-radius-md", "--radius"],
  ["--vellum-radius-lg", "--radius"],
  ["--vellum-shadow-sm", "--shadow-sm"],
  ["--vellum-shadow-md", "--shadow-md"],
  ["--vellum-glass-surface", "--vellum-surface"],
  ["--vellum-brand-soft", "--vellum-surface-muted"],
  ["--vellum-brand-border", "--vellum-border"],
];

/**
 * Applies `--vellum-*` and semantic CSS custom property fallbacks
 * (`--background`, `--card`, `--foreground`, `--primary`, `--radius`, etc.)
 * onto `document.documentElement`, prioritizing `--primary` and `--brand-primary`
 * before `--vellum-cta`.
 */
export function applyThemeTokens(
  tokens: Record<string, string> | null | undefined,
  themeMode?: string,
): void {
  if (typeof document === "undefined") return;
  const root = document.documentElement;
  if (themeMode === "dark") {
    root.classList.add("dark");
  } else if (themeMode === "light") {
    root.classList.remove("dark");
  }
  if (!tokens || typeof tokens !== "object") return;
  for (const [key, value] of Object.entries(tokens)) {
    if (key.startsWith("--") && typeof value === "string" && value.trim()) {
      root.style.setProperty(key, value);
    }
  }
  const resolvedPrimary =
    tokens["--primary"]?.trim() ||
    tokens["--brand-primary"]?.trim() ||
    tokens["--vellum-cta"]?.trim();
  if (resolvedPrimary) {
    if (!tokens["--primary"]?.trim()) {
      root.style.setProperty("--primary", resolvedPrimary);
    }
    if (!tokens["--ring"]?.trim()) {
      root.style.setProperty("--ring", resolvedPrimary);
    }
  }
  for (const [semanticVar, fallbackVar] of SEMANTIC_FALLBACK_MAP) {
    if (!tokens[semanticVar]?.trim() && tokens[fallbackVar]?.trim()) {
      root.style.setProperty(semanticVar, tokens[fallbackVar]);
    }
  }
}

/**
 * Injects the urMail Plugin SDK base stylesheet (`/_plugin-sdk/ui-base.css`)
 * into `document.head` once.
 */
export function injectBaseStyles(href = "/_plugin-sdk/ui-base.css"): void {
  if (typeof document === "undefined" || !document.head) return;
  const existing = document.getElementById("urmail-plugin-sdk-base-css");
  if (existing) return;
  const links = document.head.querySelectorAll('link[rel="stylesheet"]');
  for (let i = 0; i < links.length; i += 1) {
    if (links[i]?.getAttribute("href") === href) return;
  }
  const link = document.createElement("link");
  link.id = "urmail-plugin-sdk-base-css";
  link.rel = "stylesheet";
  link.href = href;
  document.head.appendChild(link);
}

/**
 * Creates a lightweight `t(key, fallback, params?)` translator from a plugin
 * i18n messages dictionary.
 */
export function createTranslator(
  messages: Record<string, string> | null | undefined,
): PluginTranslator {
  const dict = messages && typeof messages === "object" ? messages : {};
  return (key, fallback, params) => {
    const raw =
      typeof dict[key] === "string" && dict[key].length > 0
        ? dict[key]
        : (fallback ?? key);
    if (!params) return raw;
    return raw.replace(/\{\{\s*([^}\s]+)\s*\}\}/g, (_match, name: string) => {
      const val = params[name];
      return val === undefined || val === null ? "" : String(val);
    });
  };
}

export function createPluginUIBridge(
  options: PluginUIBridgeOptions = {},
): PluginUIBridge {
  const timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const targetOrigin = options.targetOrigin ?? "*";
  const pending = new Map<string, PendingCall>();
  const themeListeners = new Set<(payload: ThemeChangedPayload) => void>();
  let sequence = 0;
  let destroyed = false;

  const getTargetWindow = (): Pick<Window, "postMessage"> | null => {
    if (options.targetWindow) return options.targetWindow;
    if (typeof window !== "undefined" && window.parent && window.parent !== window) {
      return window.parent;
    }
    return null;
  };

  const handleMessage = (event: MessageEvent<unknown>): void => {
    const target = getTargetWindow();
    if (target && event.source && event.source !== target) {
      return;
    }
    const raw = event.data as
      | (PluginUIBridgeResponse & {
          channel?: string;
          event?: string;
          theme_mode?: string;
          tokens?: Record<string, string>;
        })
      | null
      | undefined;
    if (!raw || typeof raw !== "object") {
      return;
    }
    if (
      raw.channel === PLUGIN_UI_BRIDGE_CHANNEL &&
      raw.event === "themeChanged"
    ) {
      const payload: ThemeChangedPayload = {
        theme_mode: typeof raw.theme_mode === "string" ? raw.theme_mode : "light",
        tokens:
          raw.tokens && typeof raw.tokens === "object" ? raw.tokens : {},
      };
      for (const listener of themeListeners) {
        try {
          listener(payload);
        } catch {
          // Ignore listener errors.
        }
      }
      return;
    }
    const data = raw;
    if (typeof data.id !== "string") {
      return;
    }
    const entry = pending.get(data.id);
    if (!entry) return;
    pending.delete(data.id);
    if (entry.timer !== null) {
      clearTimeout(entry.timer);
    }
    if (data.error !== undefined) {
      const msg =
        typeof data.error === "string"
          ? data.error
          : data.error?.message || "Plugin UI bridge error";
      const err = new Error(msg);
      if (typeof data.error === "object" && data.error?.code) {
        (err as Error & { code?: string }).code = data.error.code;
      }
      entry.reject(err);
      return;
    }
    entry.resolve(data.result);
  };

  if (typeof window !== "undefined") {
    window.addEventListener("message", handleMessage);
  }

  const call = <T>(
    method: PluginBridgeMethod,
    params?: Record<string, unknown>,
  ): Promise<T> => {
    if (destroyed) {
      return Promise.reject(new Error("Plugin UI bridge has been destroyed"));
    }
    const target = getTargetWindow();
    if (!target) {
      return Promise.reject(new Error("Plugin UI bridge host window unavailable"));
    }
    const id = `urmail-ui-${++sequence}-${Date.now().toString(36)}`;
    return new Promise<T>((resolve, reject) => {
      const timer =
        timeoutMs > 0
          ? setTimeout(() => {
              if (!pending.has(id)) return;
              pending.delete(id);
              reject(new Error(`Plugin UI bridge call timed out: ${method}`));
            }, timeoutMs)
          : null;

      pending.set(id, {
        resolve: resolve as (value: unknown) => void,
        reject,
        timer,
      });

      const message: PluginUIBridgeRequest = {
        channel: PLUGIN_UI_BRIDGE_CHANNEL,
        id,
        method,
        params,
      };
      target.postMessage(message, targetOrigin);
    });
  };

  return {
    rpc<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
      return call<T>("rpc", { method, path, body });
    },
    getThemeTokens(): Promise<Record<string, string>> {
      return call<Record<string, string>>("getThemeTokens");
    },
    getContext<T extends PluginUIContext = PluginUIContext>(): Promise<T> {
      return call<T>("getContext");
    },
    async getLocale(): Promise<string> {
      const ctx = await call<PluginUIContext>("getContext");
      if (ctx && typeof ctx.locale === "string" && ctx.locale.trim()) {
        return ctx.locale.trim();
      }
      if (typeof navigator !== "undefined" && navigator.language) {
        return navigator.language;
      }
      return "en";
    },
    getTranslations(locale?: string): Promise<PluginTranslationsPayload> {
      return call<PluginTranslationsPayload>(
        "getTranslations",
        locale ? { locale } : undefined,
      );
    },
    emitAction(type: string, payload?: unknown): Promise<void> {
      return call<void>("emitAction", { type, payload });
    },
    resize(height: number): Promise<void> {
      return call<void>("resize", { height });
    },
    notify(
      level: PluginNotifyLevel,
      messageKey: string,
      params?: Record<string, unknown>,
    ): Promise<void> {
      return call<void>("notify", { level, messageKey, params });
    },
    onThemeChanged(cb: (payload: ThemeChangedPayload) => void): () => void {
      themeListeners.add(cb);
      return () => {
        themeListeners.delete(cb);
      };
    },
    async syncThemeTokens(): Promise<Record<string, string>> {
      const tokens = await call<Record<string, string>>("getThemeTokens");
      const ctx = await call<PluginUIContext>("getContext").catch(() => null);
      const mode =
        ctx && typeof ctx.theme_mode === "string" ? ctx.theme_mode : undefined;
      applyThemeTokens(tokens, mode);
      return tokens;
    },
    destroy(): void {
      if (destroyed) return;
      destroyed = true;
      themeListeners.clear();
      if (typeof window !== "undefined") {
        window.removeEventListener("message", handleMessage);
      }
      for (const [id, entry] of pending) {
        if (entry.timer !== null) {
          clearTimeout(entry.timer);
        }
        entry.reject(new Error("Plugin UI bridge destroyed"));
        pending.delete(id);
      }
    },
  };
}
