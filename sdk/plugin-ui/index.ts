/**
 * @urmail/plugin-ui-sdk — Zero-dependency postMessage Bridge client for
 * opaque-origin sandboxed plugin UI iframes.
 *
 * Licensed under the Apache License, Version 2.0.
 */

export const PLUGIN_UI_BRIDGE_CHANNEL = "urmail:plugin-ui-bridge" as const;

export type PluginNotifyLevel = "info" | "success" | "warning" | "error";

/**
 * Declarative UI extension points (`providers.ui_actions[].point`).
 * Authoritative list: `sdk/ui-contract.json` (`uiActions`, UI contract 2).
 */
export const UI_EXTENSION_POINTS = [
  "command.actions",
  "mail.message.toolbar",
  "mail.compose.toolbar",
  "mail.reading.sidebar",
  "notes.editor.toolbar",
  "tasks.item.actions",
  "settings.tabs",
  // Added within UI contract 2 (M2-C slot pre-embedding); see `uiSlots[].since`.
  "mail.message.row.badge",
  "mail.message.banner",
  "mail.folder.actions",
  "contacts.card",
  "contacts.actions",
  "calendar.event.detail",
  "calendar.event.actions",
  "tasks.item.detail",
  "notes.note.sidebar",
  "directory.person.card",
  "search.result.actions",
  "home.widgets",
] as const;

export type UIExtensionPoint = (typeof UI_EXTENSION_POINTS)[number];

/**
 * How the host renders a slot: `button` actions (a page action opens in a
 * dialog), `panel` (a page action renders inline), or `badge` (list row badge,
 * answered in one batch call per visible page — never per row).
 */
export type UISlotSurface = "button" | "panel" | "badge";

/**
 * Context fields each slot passes in `getContext().action_context`. Mirrors
 * `uiSlots[].context` in `sdk/ui-contract.json` (add-only; absent fields are
 * `null`/`undefined`). Verified by `web/packages/sdk/ui-contract.test.ts`.
 */
export interface UISlotContextMap {
  "command.actions": Record<string, never>;
  "mail.message.toolbar": MailMessageSlotContext;
  "mail.compose.toolbar": Record<string, never>;
  "mail.reading.sidebar": MailMessageSlotContext;
  "notes.editor.toolbar": { note_id?: number };
  "tasks.item.actions": { task_id?: number };
  "settings.tabs": Record<string, never>;
  "mail.message.row.badge": MailMessageSlotContext;
  "mail.message.banner": MailMessageSlotContext;
  "mail.folder.actions": { folder?: string };
  "contacts.card": ContactSlotContext;
  "contacts.actions": ContactSlotContext;
  "calendar.event.detail": CalendarEventSlotContext;
  "calendar.event.actions": CalendarEventSlotContext;
  "tasks.item.detail": { task_id?: number };
  "notes.note.sidebar": { note_id?: number; space_id?: number };
  "directory.person.card": { email?: string; display_name?: string };
  "search.result.actions": { result_type?: string; result_id?: string };
  "home.widgets": Record<string, never>;
}

export interface MailMessageSlotContext {
  folder?: string;
  uid?: number;
  uid_validity?: number;
}

export interface ContactSlotContext {
  contact_id?: string;
  email?: string;
  display_name?: string;
}

export interface CalendarEventSlotContext {
  event_uid?: string;
  calendar_id?: number;
  starts_at?: string;
  ends_at?: string;
}

/**
 * One badge in the answer to a `mail.message.row.badge` action's `badges`
 * operation. `label_key` is resolved in the app's own textdomain; `tone` is one
 * of the listed values (anything else renders as `neutral`).
 */
export interface UIRowBadge {
  label_key: string;
  tone?: "neutral" | "info" | "success" | "warning" | "danger";
}

/** Request of the `badges` operation: one page, at most 100 message UIDs. */
export interface UIRowBadgesRequest {
  folder: string;
  uid_validity?: number;
  uids: number[];
}

/** Response of the `badges` operation, keyed by UID (as a string). */
export interface UIRowBadgesResponse {
  badges: Record<string, UIRowBadge>;
}

/** Alias kept for source compatibility; same as {@link UIExtensionPoint}. */
export type WorkspaceSlotID = UIExtensionPoint;

export type PluginUIContext = Record<string, unknown>;

export interface WorkspaceContext {
  plugin_id: string;
  /**
   * Host marker of the iframe app surface (a fixed string reported by the
   * core, not one of {@link UIExtensionPoint}). The fields passed by the
   * extension point itself are in `action_context`.
   */
  slot: WorkspaceSlotID | (string & {});
  mailbox_email: string;
  locale: string;
  theme_mode: "light" | "dark" | (string & {});
  granted_scopes: string[];
  /** Fields passed by the extension point, see `uiSlots[].context` in ui-contract.json. */
  action_context?: Record<string, unknown>;
  [key: string]: unknown;
}

export type PluginBridgeMethod =
  | "rpc"
  | "getThemeTokens"
  | "getContext"
  | "getTranslations"
  | "emitAction"
  | "resize"
  | "notify"
  | "data.query"
  | "data.write"
  | "openMessage"
  | "openComposer"
  | "navigate";

/** Targets of the member-delegated data bridge. */
export type PluginDataTarget = "workspace" | "collections";

export interface PluginDataQuery {
  /**
   * `workspace`: a core:workspace@1 operation such as `contacts.list` or
   * `tasks.get`. `collections`: `describe` | `get` | `query` | `count` |
   * `aggregate` on the app's declared collections.
   */
  target: PluginDataTarget;
  op: string;
  payload?: Record<string, unknown>;
}

export interface PluginDataWrite extends PluginDataQuery {
  /**
   * Idempotency key. Reuse the same key when retrying one logical write; the
   * bridge generates one when omitted. Max 128 printable ASCII characters.
   */
  request_id?: string;
}

/** Fields the host accepts for `openComposer` (the draft is never auto-sent). */
export interface PluginComposerDraft {
  to?: string;
  cc?: string;
  bcc?: string;
  subject?: string;
  body?: string;
}

export interface PluginMessageRef {
  folder: string;
  uid: number;
  uid_validity?: number;
}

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
  /**
   * Member-delegated read of workspace data or the app's collections. Bound by
   * the delegated scopes the member granted; the host never exposes tokens.
   */
  dataQuery<T = unknown>(query: PluginDataQuery): Promise<T>;
  /**
   * Member-delegated write. Only honoured while the user is interacting with
   * this page (user activation) — call it from a click/keypress handler, not
   * from timers or on load. Deleting and batch writes make the host show a
   * core confirmation dialog first; a declined dialog rejects with code
   * `CONFIRMATION_DECLINED`.
   */
  dataWrite<T = unknown>(write: PluginDataWrite): Promise<T>;
  /** Grouped alias of {@link dataQuery} / {@link dataWrite}. */
  data: {
    query<T = unknown>(query: PluginDataQuery): Promise<T>;
    write<T = unknown>(write: PluginDataWrite): Promise<T>;
  };
  /** Opens a message of the member's mailbox in the workbench. */
  openMessage(message: PluginMessageRef): Promise<void>;
  /** Opens the composer pre-filled with a draft. Nothing is sent automatically. */
  openComposer(draft?: PluginComposerDraft): Promise<void>;
  /** Navigates the workbench to a `/workspace/...` path. */
  navigate(path: string): Promise<void>;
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
  ["--background", "--um-ground"],
  ["--card", "--um-surface"],
  ["--foreground", "--um-ink"],
  ["--primary-foreground", "--um-cta-foreground"],
  ["--border", "--um-border"],
  ["--muted", "--um-surface-muted"],
  ["--surface-muted", "--um-surface-muted"],
  ["--muted-foreground", "--um-ink-muted"],
  ["--accent", "--um-surface-muted"],
  ["--radius", "--um-radius-md"],
  ["--um-radius-sm", "--radius"],
  ["--um-radius-md", "--radius"],
  ["--um-radius-lg", "--radius"],
  ["--um-shadow-sm", "--shadow-sm"],
  ["--um-shadow-md", "--shadow-md"],
  ["--um-glass-surface", "--um-surface"],
  ["--um-brand-soft", "--um-surface-muted"],
  ["--um-brand-border", "--um-border"],
];

/**
 * Applies `--um-*` and semantic CSS custom property fallbacks
 * (`--background`, `--card`, `--foreground`, `--primary`, `--radius`, etc.)
 * onto `document.documentElement`, prioritizing `--primary` and `--brand-primary`
 * before `--um-cta`.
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
    tokens["--um-cta"]?.trim();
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

function newRequestId(): string {
  const c = (globalThis as { crypto?: { randomUUID?: () => string } }).crypto;
  if (c?.randomUUID) return c.randomUUID();
  return `urmail-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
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
    if (
      typeof window !== "undefined" &&
      window.parent &&
      window.parent !== window
    ) {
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
        theme_mode:
          typeof raw.theme_mode === "string" ? raw.theme_mode : "light",
        tokens: raw.tokens && typeof raw.tokens === "object" ? raw.tokens : {},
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
      return Promise.reject(
        new Error("Plugin UI bridge host window unavailable"),
      );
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

  const dataApi = {
    query: <T = unknown>(query: PluginDataQuery): Promise<T> =>
      call<T>("data.query", { ...query }),
    write: <T = unknown>(write: PluginDataWrite): Promise<T> =>
      call<T>("data.write", {
        ...write,
        request_id: write.request_id ?? newRequestId(),
      }),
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
    dataQuery: dataApi.query,
    dataWrite: dataApi.write,
    data: dataApi,
    openMessage(message: PluginMessageRef): Promise<void> {
      return call<void>("openMessage", { ...message });
    },
    openComposer(draft: PluginComposerDraft = {}): Promise<void> {
      return call<void>("openComposer", { ...draft });
    },
    navigate(path: string): Promise<void> {
      return call<void>("navigate", { path });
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
