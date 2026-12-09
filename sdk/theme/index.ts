/**
 * @urmail/theme-sdk — Zero-dependency SDK for urMail Webmail complete themes.
 *
 * Licensed under the Apache License, Version 2.0.
 */

export interface ThemeExtensionLayout {
  mail_accounts_style?: "tree" | "switcher" | string;
  ai_panel_position?: "sidebar" | "drawer" | string;
  banner_style?: "inline" | "card" | string;
}

export interface DeclarativeUIAction {
  id: string;
  label_key?: string;
  label?: string;
  variant?: "default" | "primary" | "outline" | "destructive" | "ghost";
  type: "call_plugin_rpc" | "open_iframe_panel" | "open_route" | string;
  method?: string;
  path?: string;
  body?: unknown;
  entry?: string;
  route?: string;
}

export interface DeclarativeUIBlock {
  type: "banner" | "badge" | "button" | "card" | "kv_list" | "action_menu";
  tone?: "info" | "success" | "warning" | "danger";
  title?: string;
  title_key?: string;
  description?: string;
  description_key?: string;
  label?: string;
  label_key?: string;
  items?: Array<{ label: string; value: string }>;
  actions?: DeclarativeUIAction[];
}

export interface DeclarativeUIPayload {
  blocks: DeclarativeUIBlock[];
}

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
  theme_type: "theme";
  version: string;
  tokens?: ThemeTokensPayload;
  stylesheets?: string[];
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
  options?: Record<string, unknown> & {
    extension_layout?: ThemeExtensionLayout;
  };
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
      theme_type: "theme",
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
