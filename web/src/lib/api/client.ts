export interface ApiError {
  error: {
    code: string;
    message?: string;
    params?: Record<string, unknown>;
    details?: unknown;
  };
}

/**
 * Hand-rolled guard for the API error envelope. Deliberately dependency-free
 * so that the whole zod runtime stays out of the first-paint bundle. Accepts
 * the same payloads the previous zod schema accepted: `error.code` must be a
 * string; `message` (string) and `params` (object) are optional; `details`
 * passes through unchecked; unknown keys are dropped.
 */
export function parseApiErrorPayload(body: unknown): ApiError | null {
  if (typeof body !== "object" || body === null) return null;
  const record = body as Record<string, unknown>;
  const err = record.error;
  if (typeof err === "object" && err !== null) {
    const { code, message, params, details } = err as {
      code?: unknown;
      message?: unknown;
      params?: unknown;
      details?: unknown;
    };
    if (typeof code !== "string") return null;
    if (message !== undefined && typeof message !== "string") return null;
    if (
      params !== undefined &&
      (typeof params !== "object" || params === null)
    ) {
      return null;
    }
    return {
      error: {
        code,
        ...(message !== undefined ? { message } : {}),
        ...(params !== undefined
          ? { params: params as Record<string, unknown> }
          : {}),
        ...(details !== undefined ? { details } : {}),
      },
    };
  }

  // RFC 9457 Problem JSON: { type, title, status, detail, instance, code }
  const { code, detail, title, status } = record;
  if (
    typeof code === "string" ||
    (typeof status === "number" &&
      (typeof detail === "string" || typeof title === "string"))
  ) {
    const resolvedCode =
      typeof code === "string" && code.length > 0
        ? code
        : typeof status === "number" && status >= 400 && status < 500
          ? "REQUEST_FAILED"
          : "INTERNAL_ERROR";
    const resolvedMessage =
      typeof detail === "string" && detail.length > 0
        ? detail
        : typeof title === "string" && title.length > 0
          ? title
          : undefined;
    const extraParams: Record<string, unknown> = {};
    if (typeof record.plugin_id === "string") {
      extraParams.plugin_id = record.plugin_id;
    }
    if (typeof record.plugin_name === "string") {
      extraParams.plugin_name = record.plugin_name;
    }
    if (Array.isArray(record.required_scopes)) {
      extraParams.required_scopes = record.required_scopes;
    }
    return {
      error: {
        code: resolvedCode,
        ...(resolvedMessage !== undefined ? { message: resolvedMessage } : {}),
        ...(Object.keys(extraParams).length > 0 ? { params: extraParams } : {}),
      },
    };
  }

  return null;
}

/** A message that looks like an i18n catalogue key, e.g. "error.CONFLICT". */
const I18N_KEY_PATTERN = /^[a-z][a-zA-Z0-9]*(\.[a-zA-Z0-9_-]+)+$/;

export function looksLikeI18nKey(value: string): boolean {
  return I18N_KEY_PATTERN.test(value);
}

export class ApiRequestError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfterMs?: number;
  /** The backend-provided message, which doubles as an i18n catalogue key. */
  readonly messageKey: string;
  readonly params: Record<string, unknown>;
  /** Structured, code-specific context (M5: `required_ack`, `lock_reason`). */
  readonly details?: unknown;

  constructor(status: number, body: ApiError, retryAfterMs?: number) {
    super(body.error.message || body.error.code);
    this.name = "ApiRequestError";
    this.status = status;
    this.retryAfterMs = retryAfterMs;
    this.code = body.error.code;
    this.messageKey = body.error.message ?? "";
    this.params = body.error.params ?? {};
    this.details = body.error.details;
  }
}

export interface ApiErrorMessage {
  /** i18n key to render, possibly with interpolation params. */
  key: string;
  params: Record<string, unknown>;
}

/**
 * Map a thrown error to an i18n key so that every user-visible message is
 * localised. Resolution order for API errors:
 *   1. `error.<CODE>` from the catalogue's error.* series;
 *   2. the backend `message` when it is itself a catalogue key;
 *   3. the caller's fallback key.
 */
export function getApiErrorKey(
  err: unknown,
  fallbackKey = "error.REQUEST_FAILED",
): ApiErrorMessage {
  if (err instanceof ApiRequestError) {
    const codeKey = `error.${err.code}`;
    if (looksLikeI18nKey(codeKey)) {
      return { key: codeKey, params: err.params };
    }
    if (err.messageKey && looksLikeI18nKey(err.messageKey)) {
      return { key: err.messageKey, params: err.params };
    }
    return { key: fallbackKey, params: {} };
  }
  return { key: fallbackKey, params: {} };
}

const SESSION_TOKEN_KEY = "urmail.session-token";
const CSRF_TOKEN_KEY = "urmail.csrf-token";
const MAILBOX_TOKEN_KEY = "urmail.mailbox-token";
const MAILBOX_ADDRESS_KEY = "urmail.mailbox-address";
const CSRF_COOKIE_NAME = "urmail_csrf";

let inMemorySessionToken: string | null = null;
let inMemoryCsrfToken: string | null = null;

export function readCookie(name: string): string | null {
  if (typeof document === "undefined") return null;
  const cookies = document.cookie ? document.cookie.split(";") : [];
  for (const raw of cookies) {
    const idx = raw.indexOf("=");
    if (idx < 0) continue;
    const key = raw.slice(0, idx).trim();
    if (key === name) {
      const value = raw.slice(idx + 1).trim();
      try {
        return decodeURIComponent(value);
      } catch {
        return value;
      }
    }
  }
  return null;
}

export function getSessionToken(): string | null {
  return inMemorySessionToken;
}

export function setSessionToken(token: string, _remember = true): void {
  inMemorySessionToken = token || null;
}

export function getCSRFToken(): string | null {
  return readCookie(CSRF_COOKIE_NAME) || inMemoryCsrfToken;
}

export function setCSRFToken(csrf: string, _remember = true): void {
  inMemoryCsrfToken = csrf || null;
}

export function clearAuth({ keepMailbox = false } = {}): void {
  inMemorySessionToken = null;
  inMemoryCsrfToken = null;
  clearApiEtagCache();
  if (typeof window === "undefined") return;
  try {
    window.localStorage.removeItem(SESSION_TOKEN_KEY);
    window.localStorage.removeItem(CSRF_TOKEN_KEY);
    window.sessionStorage.removeItem(SESSION_TOKEN_KEY);
    window.sessionStorage.removeItem(CSRF_TOKEN_KEY);
    if (!keepMailbox) {
      window.localStorage.removeItem(MAILBOX_TOKEN_KEY);
      window.sessionStorage.removeItem(MAILBOX_TOKEN_KEY);
    }
  } catch {
    // Ignore storage errors
  }
}

export interface RequestOptions {
  cache?: RequestCache;
  method?: "GET" | "POST" | "PATCH" | "PUT" | "DELETE";
  body?: unknown;
  signal?: AbortSignal;
  idempotencyKey?: string;
  headers?: Record<string, string>;
  /**
   * Wall-clock cap for this request in milliseconds. `0` disables the cap.
   * Defaults to {@link DEFAULT_REQUEST_TIMEOUT_MS}; the caller's `signal`
   * (when given) aborts the request independently of the timer.
   */
  timeoutMs?: number;
}

/** Default wall-clock cap so a hung upstream cannot pend forever (FE-006). */
export const DEFAULT_REQUEST_TIMEOUT_MS = 30_000;

export interface ComposedAbortSignal {
  signal: AbortSignal;
  /** Detaches the timer/listener; call when the request settles. */
  cleanup: () => void;
}

/**
 * Merge a wall-clock timeout with the caller's optional abort signal into one
 * signal. Hand-rolled (no `AbortSignal.any`) so jsdom/older engines behave
 * the same as Chromium.
 */
export function composeAbortSignal(
  timeoutMs: number,
  external?: AbortSignal,
): ComposedAbortSignal {
  if (!timeoutMs) {
    if (external) return { signal: external, cleanup: () => {} };
    return { signal: new AbortController().signal, cleanup: () => {} };
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  if (external?.aborted) {
    clearTimeout(timer);
    controller.abort();
    return { signal: controller.signal, cleanup: () => {} };
  }
  const onExternalAbort = () => controller.abort();
  external?.addEventListener("abort", onExternalAbort);
  return {
    signal: controller.signal,
    cleanup: () => {
      clearTimeout(timer);
      external?.removeEventListener("abort", onExternalAbort);
    },
  };
}

/**
 * M4①: in-memory ETag revalidation cache. GET responses that carry an
 * ETag are cached; replaying the same GET sends If-None-Match and a 304
 * reuses the local payload without re-reading the body. Bounded FIFO so
 * long sessions cannot grow it without limit. Conditional GETs keep the
 * X-Render-Cache contract intact — the server still observes hits/misses.
 */
const ETAG_CACHE_LIMIT = 256;
const etagCache = new Map<string, { etag: string; payload: unknown }>();

function getActiveCacheIdentity(): string {
  if (typeof window === "undefined") return "";
  try {
    return (
      window.sessionStorage.getItem(MAILBOX_ADDRESS_KEY) ||
      window.localStorage.getItem(MAILBOX_ADDRESS_KEY) ||
      ""
    ).toLowerCase();
  } catch {
    return "";
  }
}

export function etagCacheKey(
  method: string,
  path: string,
  token: string | null,
  identity?: string,
): string {
  const resolvedIdentity =
    identity !== undefined ? identity.toLowerCase() : getActiveCacheIdentity();
  return `${method} ${token ?? ""} ${resolvedIdentity} ${path}`;
}

/** Drop every cached ETag entry (used on login, logout, and account switch). */
export function clearApiEtagCache(): void {
  etagCache.clear();
}

/** Test hook: drop every cached ETag entry. */
export function clearEtagCacheForTests(): void {
  clearApiEtagCache();
}

export interface RevalidatingFetchResult<T> {
  response: Response;
  /** True when a 304 reused the cached payload (body already parsed). */
  fromCache: boolean;
  /** Cached payload, set only when fromCache is true. */
  payload?: T;
}

/**
 * Shared fetch funnel for clients that support ETag revalidation. Attaches
 * If-None-Match when a cached entry exists for the key and resolves a 304
 * from the cache; every other status comes back untouched for the caller's
 * error handling.
 */
export async function revalidatingFetch<T>(
  path: string,
  init: RequestInit,
  method: string,
  key: string,
): Promise<RevalidatingFetchResult<T>> {
  const headers = init.headers as Record<string, string>;
  const cached = method === "GET" ? etagCache.get(key) : undefined;
  if (cached) headers["If-None-Match"] = cached.etag;

  const response = await fetch(path, init);

  if (cached && response.status === 304) {
    return { response, fromCache: true, payload: cached.payload as T };
  }
  return { response, fromCache: false };
}

/** Store a parsed GET payload when the response carried an ETag. */
export function noteEtagResponse(
  key: string,
  response: Response,
  payload: unknown,
): void {
  // Optional chain keeps hand-rolled fetch mocks (no headers) working.
  const etag = response.headers?.get("ETag");
  if (!etag) return;
  etagCache.delete(key);
  etagCache.set(key, { etag, payload });
  while (etagCache.size > ETAG_CACHE_LIMIT) {
    const oldest = etagCache.keys().next().value;
    if (oldest === undefined) break;
    etagCache.delete(oldest);
  }
}

export const ADMIN_SESSION_EXPIRED_EVENT = "urmail:admin-session-expired";

/** Error code of both the console (403) and Open API (401) step-up challenge. */
const STEP_UP_REQUIRED_CODE = "STEP_UP_REQUIRED";

/** Error codes returned by /api/v1/auth/step-up when verification fails (session still valid). */
const STEP_UP_CREDENTIAL_ERROR_CODES = new Set([
  "INVALID_CREDENTIALS",
  "MFA_INVALID_CODE",
]);

function isStepUpCredentialFailure(
  path: string,
  code: string | undefined,
): boolean {
  const pathname = path.split("?")[0];
  return (
    pathname === "/api/v1/auth/step-up" &&
    typeof code === "string" &&
    STEP_UP_CREDENTIAL_ERROR_CODES.has(code)
  );
}

function isSessionExpiryExcludedPath(path: string): boolean {
  const pathname = path.split("?")[0];
  return (
    pathname === "/api/v1/auth/login" ||
    pathname === "/api/v1/auth/unified-login" ||
    pathname === "/api/v1/auth/mfa/verify" ||
    pathname === "/unified-login" ||
    pathname === "/mfa/verify"
  );
}

export async function request<T>(
  path: string,
  options: RequestOptions = {},
): Promise<T> {
  const { method = "GET", body, signal, idempotencyKey } = options;
  const timeout = options.timeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS;
  const composed = composeAbortSignal(timeout, signal);

  const isFormData =
    typeof FormData !== "undefined" && body instanceof FormData;
  const headers: Record<string, string> = {
    Accept: "application/json",
    ...(options.headers ?? {}),
  };
  if (body !== undefined && !isFormData) {
    headers["Content-Type"] = "application/json";
  }
  if (idempotencyKey) headers["Idempotency-Key"] = idempotencyKey;

  const token = getSessionToken();
  if (token) headers.Authorization = `Bearer ${token}`;

  const csrf = getCSRFToken();
  if (csrf && method !== "GET") {
    headers["X-CSRF-Token"] = csrf;
  }

  const cacheKey = etagCacheKey(method, path, token);
  try {
    const { response, fromCache, payload } = await revalidatingFetch<T>(
      path,
      {
        method,
        headers,
        credentials: "include",
        signal: composed.signal,
        cache: options.cache,
        body:
          body === undefined
            ? undefined
            : isFormData
              ? (body as unknown as BodyInit)
              : JSON.stringify(body),
      },
      method,
      cacheKey,
    );

    if (fromCache) return payload as T;

    if (!response.ok) {
      let parsed: ApiError | null = null;
      try {
        parsed = parseApiErrorPayload(await response.json());
      } catch {
        // Unparseable body falls through to the bounded INTERNAL_ERROR below.
      }
      // A 401 normally means the session is gone. The Open API answers a
      // missing/expired step-up token with 401 `STEP_UP_REQUIRED` instead: the
      // session is fine and the caller must re-verify (see `useStepUpRetry`),
      // so it must not log the user out.
      if (
        response.status === 401 &&
        parsed?.error.code !== STEP_UP_REQUIRED_CODE &&
        !isStepUpCredentialFailure(path, parsed?.error.code) &&
        typeof window !== "undefined" &&
        !isSessionExpiryExcludedPath(path)
      ) {
        window.dispatchEvent(new CustomEvent(ADMIN_SESSION_EXPIRED_EVENT));
      }
      throw new ApiRequestError(
        response.status,
        parsed ?? {
          error: { code: "INTERNAL_ERROR", message: "error.INTERNAL_ERROR" },
        },
      );
    }

    if (response.status === 204) return undefined as T;
    const data = (await response.json()) as T;
    noteEtagResponse(cacheKey, response, data);
    return data;
  } finally {
    composed.cleanup();
  }
}
