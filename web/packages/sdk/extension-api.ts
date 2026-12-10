import type { ExtensionLease } from "./extension-leases";

export interface ExtensionApiClient {
  request<T = unknown>(path: string, init?: RequestInit): Promise<T>;
  get<T = unknown>(path: string): Promise<T>;
  post<T = unknown>(path: string, body?: unknown): Promise<T>;
}

/**
 * Path prefixes (segment-aligned, case-insensitive) that the extension API
 * refuses to reach. They cover credential / session / admin surfaces, derived
 * from the routes registered in internal/api/router.go:
 *
 * - `/api/v1/auth`            login, MFA, step-up, session management
 * - `/api/v1/console`         console-only appearance / theme / plugin admin
 * - `/api/v1/admin(s)`        admin management and RBAC
 * - `/api/v1/system`          platform settings, certificates, backups, sites
 * - `/api/v1/oauth`           OAuth consent / token endpoints
 * - `/api/v1/internal`        service-to-service routes
 * - `/api/v1/{domains,mailboxes,aliases,dns,compliance,mail}`
 *                             console-level mail administration
 * - `/api/v1/{audit,notifications,support,onboarding}`
 *                             console-level audit / alerting / support / setup
 * - `/api/v1/{themes,appearance,branding}`
 *                             theme / appearance / branding assets and settings
 * - `/api/v1/{tls-reports,roundcube,eas,carddav,caldav}`
 *                             transport reports and protocol bridges
 * - `/api/v1/mailbox/{password,mfa,app-passwords,session}`
 *                             mailbox credential and session endpoints
 * - `/api/v1/mailbox/{forwarding-targets,rules,sieve,eas,data,identities,carddav,caldav}`
 *                             mailbox-level mail routing, protocol and import surfaces
 * - `/api/open`, `/api/plugin` Open API and plugin-host APIs (own credentials)
 *
 * Two more rules need to know WHICH extension is calling and live in
 * `isDeniedExtensionApiPath` (see `OWNED_PLUGIN_ROUTES`):
 *
 * - `/api/v1/mailbox/plugins/<id>/rpc[/...]` may only target the caller's own
 *   plugin id (no cross-plugin RPC);
 * - `/api/v1/mailbox/connected-apps` is denied except for the caller's own
 *   `/<id>/bind-token` (the only part official plugins need).
 *
 * This is a guard rail for the host-provided API client; same-origin ESM can
 * still call `fetch` directly, which is why same-origin execution requires an
 * explicit admin approval (see the trust model in the isolation plan).
 */
export const DENIED_EXTENSION_API_PREFIXES: readonly string[] = Object.freeze([
  "/api/v1/auth",
  "/api/v1/console",
  "/api/v1/admin",
  "/api/v1/admins",
  "/api/v1/system",
  "/api/v1/oauth",
  "/api/v1/internal",
  "/api/v1/domains",
  "/api/v1/mailboxes",
  "/api/v1/aliases",
  "/api/v1/dns",
  "/api/v1/compliance",
  "/api/v1/mail",
  "/api/v1/audit",
  "/api/v1/notifications",
  "/api/v1/support",
  "/api/v1/themes",
  "/api/v1/appearance",
  "/api/v1/onboarding",
  "/api/v1/tls-reports",
  "/api/v1/roundcube",
  "/api/v1/eas",
  "/api/v1/branding",
  "/api/v1/carddav",
  "/api/v1/caldav",
  "/api/v1/mailbox/password",
  "/api/v1/mailbox/mfa",
  "/api/v1/mailbox/app-passwords",
  "/api/v1/mailbox/session",
  "/api/v1/mailbox/forwarding-targets",
  "/api/v1/mailbox/rules",
  "/api/v1/mailbox/sieve",
  "/api/v1/mailbox/eas",
  "/api/v1/mailbox/data",
  "/api/v1/mailbox/identities",
  "/api/v1/mailbox/carddav",
  "/api/v1/mailbox/caldav",
  "/api/open",
  "/api/plugin",
]);

function safeDecode(value: string): string {
  let current = value;
  // Decode up to twice so `%252e%252e` style double encoding is normalised.
  for (let i = 0; i < 2; i += 1) {
    try {
      const next = decodeURIComponent(current);
      if (next === current) break;
      current = next;
    } catch {
      break;
    }
  }
  return current;
}

/**
 * Decodes, lower-cases and splits a pathname into segments, dropping empty
 * (`//`) and `.` segments and resolving `..`, so every prefix check below is
 * segment-aligned and cannot be dodged by encoding, case or dot segments.
 */
function normalisePathSegments(pathname: string): string[] {
  const out: string[] = [];
  for (const raw of safeDecode(pathname).toLowerCase().split("/")) {
    const seg = raw.trim();
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      out.pop();
      continue;
    }
    out.push(seg);
  }
  return out;
}

const DENIED_PREFIX_SEGMENTS: readonly (readonly string[])[] =
  DENIED_EXTENSION_API_PREFIXES.map((p) => p.split("/").filter(Boolean));

function hasSegmentPrefix(
  segments: readonly string[],
  prefix: readonly string[],
): boolean {
  return (
    segments.length >= prefix.length &&
    prefix.every((seg, i) => segments[i] === seg)
  );
}

/** `plugin:<id>` -> `<id>`; anything else (themes, malformed) -> `null`. */
export function pluginIdFromNamespace(
  namespace: string | null | undefined,
): string | null {
  if (typeof namespace !== "string" || !namespace.startsWith("plugin:")) {
    return null;
  }
  const id = namespace.slice("plugin:".length).trim().toLowerCase();
  return id === "" ? null : id;
}

/**
 * `owner` is the calling extension's namespace (`plugin:<id>` / `theme:<id>`).
 * `undefined` skips the per-extension ownership rules (used by the host-level
 * client, which sits behind the guard); `null` or a theme namespace means
 * "no owning plugin", so plugin-scoped routes are always denied.
 */
export function isDeniedExtensionApiPath(
  pathname: string,
  owner?: string | null,
): boolean {
  const segments = normalisePathSegments(pathname);
  if (DENIED_PREFIX_SEGMENTS.some((p) => hasSegmentPrefix(segments, p))) {
    return true;
  }
  if (owner === undefined) return false;
  const ownerId = pluginIdFromNamespace(owner);

  // /api/v1/mailbox/plugins/<id>/rpc[/...]: own plugin only.
  if (
    hasSegmentPrefix(segments, ["api", "v1", "mailbox", "plugins"]) &&
    segments[5] === "rpc"
  ) {
    return ownerId === null || segments[4] !== ownerId;
  }
  // /api/v1/mailbox/connected-apps...: only the own `/<id>/bind-token`.
  if (hasSegmentPrefix(segments, ["api", "v1", "mailbox", "connected-apps"])) {
    return !(
      ownerId !== null &&
      segments.length === 6 &&
      segments[4] === ownerId &&
      segments[5] === "bind-token"
    );
  }
  return false;
}

/**
 * Validates and normalises a path for the extension API. Returns
 * `pathname + search`, throws for anything that is not a same-origin `/api/`
 * URL or that targets a denied (sensitive) prefix. See
 * `isDeniedExtensionApiPath` for the meaning of `owner`.
 */
export function assertExtensionApiPath(
  path: string,
  owner?: string | null,
): string {
  const trimmed = String(path ?? "").trim();
  if (!trimmed || trimmed.startsWith("//") || trimmed.includes("\\")) {
    throw new Error(`Disallowed extension API URL: ${path}`);
  }
  const resolved = new URL(trimmed, window.location.origin);
  if (
    resolved.origin !== window.location.origin ||
    !resolved.pathname.startsWith("/api/")
  ) {
    throw new Error(`Disallowed extension API URL: ${path}`);
  }
  if (/%2f|%5c|%00/i.test(resolved.pathname)) {
    throw new Error(`Disallowed extension API URL: ${path}`);
  }
  if (isDeniedExtensionApiPath(resolved.pathname, owner)) {
    console.warn(
      `[sdk/extension] Blocked extension API request to sensitive path "${resolved.pathname}"`,
    );
    throw new Error(`Disallowed extension API URL: ${path}`);
  }
  return `${resolved.pathname}${resolved.search}`;
}

export interface ExtensionApiClientOptions {
  /** Returns an optional bearer token for mailbox-session authentication. */
  getAuthToken?: () => string | null | undefined;
  /** Returns the current CSRF token for state-changing requests. */
  getCSRFToken?: () => string | null | undefined;
}

function readCookieValue(name: string): string | null {
  if (typeof document === "undefined" || !document.cookie) {
    return null;
  }
  for (const pair of document.cookie.split(";")) {
    const idx = pair.indexOf("=");
    if (idx === -1) continue;
    if (pair.slice(0, idx).trim() === name) {
      return decodeURIComponent(pair.slice(idx + 1).trim());
    }
  }
  return null;
}

/** Builds the single, host-provided API client used by extension contexts. */
export function createExtensionApiClient(
  options: ExtensionApiClientOptions = {},
): ExtensionApiClient {
  const request = async <T = unknown>(
    path: string,
    init?: RequestInit,
  ): Promise<T> => {
    const safePath = assertExtensionApiPath(path);
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = new Headers(init?.headers);
    const token = options.getAuthToken?.();
    if (token && !headers.has("Authorization")) {
      headers.set("Authorization", `Bearer ${token}`);
    }
    if (
      method !== "GET" &&
      method !== "HEAD" &&
      method !== "OPTIONS" &&
      !headers.has("X-CSRF-Token")
    ) {
      const csrf =
        options.getCSRFToken?.() ??
        readCookieValue("__Host-urmail_csrf") ??
        readCookieValue("urmail_csrf");
      if (csrf) {
        headers.set("X-CSRF-Token", csrf);
      }
    }
    const response = await globalThis.fetch(safePath, {
      credentials: "same-origin",
      ...init,
      headers,
    });
    if (!response.ok) {
      throw new Error(`Request failed (${response.status}): ${safePath}`);
    }
    // No-content answers (204/205/304, `Content-Length: 0`, or an empty body)
    // carry nothing to parse; calling `.json()` on them would throw.
    if (
      response.status === 204 ||
      response.status === 205 ||
      response.status === 304 ||
      response.headers.get("Content-Length") === "0"
    ) {
      return undefined as T;
    }
    const text = await response.text();
    if (text.trim() === "") {
      return undefined as T;
    }
    return JSON.parse(text) as T;
  };

  return {
    request,
    get: <T = unknown>(path: string) => request<T>(path, { method: "GET" }),
    post: <T = unknown>(path: string, body?: unknown) =>
      request<T>(path, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
      }),
  };
}

/**
 * Wraps any API client so it (a) validates every path against the sensitive
 * prefix deny list and the per-extension ownership rules and (b) stops working once the extension lease is revoked.
 */
export function guardExtensionApiClient(
  api: ExtensionApiClient,
  lease?: ExtensionLease | null,
  /**
   * Namespace of the extension that owns this client (`plugin:<id>` /
   * `theme:<id>`); defaults to the lease's namespace. Without any owner,
   * plugin-scoped routes (plugin RPC, connected-apps) are denied.
   */
  owner?: string | null,
): ExtensionApiClient {
  const ownerNamespace = owner ?? lease?.namespace ?? null;
  const ensureActive = (): void => {
    if (lease && !lease.isActive()) {
      throw new Error(`Extension "${lease.namespace}" is no longer active`);
    }
  };
  const request = <T = unknown>(
    path: string,
    init?: RequestInit,
  ): Promise<T> => {
    try {
      ensureActive();
      const safePath = assertExtensionApiPath(path, ownerNamespace);
      return api.request<T>(safePath, init);
    } catch (err) {
      return Promise.reject(err);
    }
  };
  return {
    request,
    get: <T = unknown>(path: string) => request<T>(path, { method: "GET" }),
    post: <T = unknown>(path: string, body?: unknown) =>
      request<T>(path, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
      }),
  };
}
