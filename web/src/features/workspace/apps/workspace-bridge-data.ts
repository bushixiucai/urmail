import { mailboxRequest } from "@/features/webmail/mailbox-api";

/**
 * Host side of the `data.query` / `data.write` Host Bridge methods.
 *
 * The iframe never sees a token: the host forwards the call to the member-session
 * route `/api/v1/mailbox/plugins/<id>/bridge/data.(query|write)`, where the
 * server re-checks AppAccess, the delegated scopes and the mailbox identity.
 * The checks here (payload cap, rate limit, user activation, confirm dialog)
 * are the first line of defence, not the only one.
 */

/** Cap for one bridge request body; the server enforces the same ceiling. */
export const BRIDGE_MAX_PAYLOAD_BYTES = 256 * 1024;
/** Client side limits per app frame, mirroring the server's per-minute budgets. */
export const BRIDGE_QUERY_PER_MINUTE = 120;
export const BRIDGE_WRITE_PER_MINUTE = 30;
const BRIDGE_WINDOW_MS = 60_000;
const BRIDGE_TARGETS = new Set(["workspace", "collections"]);
const BRIDGE_REQUEST_ID_MAX = 128;
const BRIDGE_OP_MAX = 64;

/** Error with a stable `code` the iframe SDK exposes as `error.code`. */
export class BridgeError extends Error {
  readonly code: string;
  constructor(code: string, message?: string) {
    super(message ?? code);
    this.name = "BridgeError";
    this.code = code;
  }
}

export interface BridgeRateLimiter {
  /** Records one call and returns false when the budget for `kind` is spent. */
  take(kind: "query" | "write", now?: number): boolean;
}

/** Sliding one-minute window per kind. */
export function createBridgeRateLimiter(
  limits: { query: number; write: number } = {
    query: BRIDGE_QUERY_PER_MINUTE,
    write: BRIDGE_WRITE_PER_MINUTE,
  },
): BridgeRateLimiter {
  const hits: Record<"query" | "write", number[]> = { query: [], write: [] };
  return {
    take(kind, now = Date.now()) {
      const bucket = hits[kind].filter((at) => now - at < BRIDGE_WINDOW_MS);
      hits[kind] = bucket;
      if (bucket.length >= limits[kind]) return false;
      bucket.push(now);
      return true;
    },
  };
}

function utf8Length(value: string): number {
  if (typeof TextEncoder !== "undefined") {
    return new TextEncoder().encode(value).length;
  }
  return value.length;
}

export interface BridgeDataRequest {
  target: "workspace" | "collections";
  op: string;
  payload?: unknown;
  requestId?: string;
}

/** Validates and normalizes the iframe-provided params. Throws BridgeError. */
export function parseBridgeDataParams(
  params: Record<string, unknown>,
): BridgeDataRequest {
  const target = params.target;
  if (typeof target !== "string" || !BRIDGE_TARGETS.has(target)) {
    throw new BridgeError("INVALID_ARGUMENT", "Unsupported data target");
  }
  const op = typeof params.op === "string" ? params.op.trim() : "";
  if (!op || op.length > BRIDGE_OP_MAX || !/^[a-z][a-z0-9_.]*$/.test(op)) {
    throw new BridgeError("INVALID_ARGUMENT", "Invalid data operation");
  }
  const payload = params.payload;
  if (
    payload !== undefined &&
    (payload === null || typeof payload !== "object" || Array.isArray(payload))
  ) {
    throw new BridgeError("INVALID_ARGUMENT", "Payload must be an object");
  }
  const rawId = params.request_id;
  let requestId: string | undefined;
  if (rawId !== undefined) {
    if (
      typeof rawId !== "string" ||
      !rawId ||
      rawId.length > BRIDGE_REQUEST_ID_MAX
    ) {
      throw new BridgeError("INVALID_ARGUMENT", "Invalid request_id");
    }
    requestId = rawId;
  }
  return {
    target: target as BridgeDataRequest["target"],
    op,
    payload,
    requestId,
  };
}

/**
 * True while the user's last gesture happened inside this iframe. Browsers
 * propagate an iframe gesture to the embedding window's transient activation
 * (about five seconds); requiring the iframe to also hold focus keeps a click
 * elsewhere on the workbench from unlocking writes.
 */
export function hasFrameUserActivation(
  frame: HTMLIFrameElement | null,
  fallbackAt: number,
  now: number = Date.now(),
): boolean {
  const activation =
    typeof navigator !== "undefined" ? navigator.userActivation : undefined;
  const inFrame =
    typeof document !== "undefined" &&
    Boolean(frame) &&
    document.activeElement === frame;
  if (activation) return activation.isActive && inFrame;
  // Browsers without the UserActivation API: our own trusted-gesture timestamp.
  return inFrame && now - fallbackAt < USER_ACTIVATION_FALLBACK_MS;
}

const USER_ACTIVATION_FALLBACK_MS = 5_000;

export function newBridgeRequestId(): string {
  if (typeof crypto !== "undefined" && "randomUUID" in crypto) {
    return crypto.randomUUID();
  }
  return `req-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function errorField(err: unknown, field: "status" | "code"): unknown {
  return err && typeof err === "object"
    ? (err as Record<string, unknown>)[field]
    : undefined;
}

export interface BridgeCallOptions {
  pluginId: string;
  request: BridgeDataRequest;
  mode: "query" | "write";
  /** Asks the user (core dialog) to confirm a high-risk write. */
  confirm: (request: BridgeDataRequest) => Promise<boolean>;
}

/** Forwards one validated call; handles the server's 428 confirm round trip. */
export async function callBridgeData(
  opts: BridgeCallOptions,
): Promise<unknown> {
  const { pluginId, request, mode } = opts;
  const url = `/api/v1/mailbox/plugins/${encodeURIComponent(pluginId)}/bridge/data.${mode}`;
  const send = async (confirmed: boolean) => {
    const body: Record<string, unknown> = {
      target: request.target,
      op: request.op,
      payload: request.payload ?? {},
    };
    if (mode === "write") {
      body.request_id = request.requestId ?? newBridgeRequestId();
      body.user_activation = true;
      if (confirmed) body.confirmed = true;
    }
    if (utf8Length(JSON.stringify(body)) > BRIDGE_MAX_PAYLOAD_BYTES) {
      throw new BridgeError("PAYLOAD_TOO_LARGE", "Bridge payload too large");
    }
    return mailboxRequest<{ data?: unknown }>(url, { method: "POST", body });
  };
  try {
    const result = await send(false);
    return result?.data ?? null;
  } catch (err) {
    if (
      mode === "write" &&
      errorField(err, "status") === 428 &&
      errorField(err, "code") === "CONFIRMATION_REQUIRED"
    ) {
      if (!(await opts.confirm(request))) {
        throw new BridgeError("CONFIRMATION_DECLINED", "Declined by user");
      }
      const result = await send(true);
      return result?.data ?? null;
    }
    const code = errorField(err, "code");
    if (typeof code === "string" && code) {
      throw new BridgeError(code, err instanceof Error ? err.message : code);
    }
    throw err;
  }
}

/** Normalizes the `openMessage` params into a safe in-app path. */
export function messagePathFromParams(
  params: Record<string, unknown>,
): string | null {
  const folder = typeof params.folder === "string" ? params.folder.trim() : "";
  const uid = Number(params.uid);
  if (
    !folder ||
    folder.length > 256 ||
    !Number.isSafeInteger(uid) ||
    uid <= 0
  ) {
    return null;
  }
  const query = new URLSearchParams();
  // The reader expects the folder path as stored; URLSearchParams encodes it once.
  query.set("folder", folder);
  query.set("uid", String(uid));
  return `/workspace/mail/read?${query.toString()}`;
}

export const COMPOSER_LIMITS = {
  address: 2048,
  subject: 998,
  body: 16_000,
} as const;

/** Clamps `openComposer` params to the caps the compose route accepts. */
export function composerQueryFromParams(
  params: Record<string, unknown>,
): URLSearchParams {
  const out = new URLSearchParams();
  const put = (key: string, max: number) => {
    const value = params[key];
    if (typeof value === "string" && value) {
      out.set(key, value.slice(0, max));
    }
  };
  put("to", COMPOSER_LIMITS.address);
  put("cc", COMPOSER_LIMITS.address);
  put("bcc", COMPOSER_LIMITS.address);
  put("subject", COMPOSER_LIMITS.subject);
  put("body", COMPOSER_LIMITS.body);
  return out;
}
