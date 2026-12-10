/**
 * Boot watchdog for same-origin extension ESM.
 *
 * A synchronous infinite loop inside an extension cannot be interrupted, so
 * the workspace protects itself across reloads instead:
 *
 * 1. Before loading extensions a marker `{ ts, failures }` is written to
 *    `sessionStorage` under `urmail.ext.boot`.
 * 2. When the first activation round finished without a timeout and the page
 *    stayed idle for ~2s, the marker is removed.
 * 3. If a later start still finds the marker, the previous boot never
 *    completed (hang, kill, reload during the loop): `failures` is incremented.
 *    Once `failures >= 2` this start enters safe mode (no extensions, no theme
 *    ESM) and keeps doing so until the user explicitly exits safe mode.
 *
 * Two guards keep ordinary navigation from being counted as a hang:
 * - a marker younger than `EXT_BOOT_MIN_FAILURE_AGE_MS` is not counted (a fast
 *   reload / quick in and out within the idle window is not a hang);
 * - once the boot completed without a timeout (the workbench rendered), the
 *   marker is also cleared on `pagehide`, before the idle timer would fire.
 *
 * `?safe_mode=1` and the server flag `safe_mode: true` also force safe mode.
 */

export const EXT_BOOT_STORAGE_KEY = "urmail.ext.boot";
export const EXT_BOOT_FAILURE_THRESHOLD = 2;
export const EXT_BOOT_IDLE_CLEAR_MS = 2000;
/**
 * A leftover marker only counts as a failed boot when it is older than this.
 * A genuinely hung page stays frozen for far longer before the user reloads it.
 */
export const EXT_BOOT_MIN_FAILURE_AGE_MS = 5000;
export const SAFE_MODE_QUERY_PARAM = "safe_mode";

export type SafeModeReason = "query" | "server" | "watchdog";

export interface ExtensionBootDecision {
  safeMode: boolean;
  reason?: SafeModeReason;
  /** Consecutive incomplete boots counted so far (including this start). */
  failures: number;
}

interface BootMarker {
  ts: number;
  failures: number;
}

export interface WatchdogEnv {
  storage?: Pick<Storage, "getItem" | "setItem" | "removeItem"> | null;
  search?: string;
  now?: () => number;
}

let pageDecision: ExtensionBootDecision | null = null;
let pageFailures = 0;
let idleTimer: ReturnType<typeof setTimeout> | null = null;
let pageHideHandler: (() => void) | null = null;

function getStorage(env: WatchdogEnv): WatchdogEnv["storage"] {
  if (env.storage !== undefined) return env.storage;
  try {
    return typeof window !== "undefined" ? window.sessionStorage : null;
  } catch {
    return null;
  }
}

function readMarker(env: WatchdogEnv): BootMarker | null {
  try {
    const raw = getStorage(env)?.getItem(EXT_BOOT_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<BootMarker> | null;
    if (!parsed || typeof parsed !== "object") return null;
    const failures = Number(parsed.failures);
    return {
      ts: Number(parsed.ts) || 0,
      failures: Number.isFinite(failures) && failures > 0 ? failures : 0,
    };
  } catch {
    // A corrupt marker counts as "present" with zero failures so far.
    return { ts: 0, failures: 0 };
  }
}

function writeMarker(env: WatchdogEnv, failures: number): void {
  try {
    const marker: BootMarker = { ts: (env.now ?? Date.now)(), failures };
    getStorage(env)?.setItem(EXT_BOOT_STORAGE_KEY, JSON.stringify(marker));
  } catch {
    // sessionStorage may be unavailable (private mode quotas); degrade silently.
  }
}

function cancelIdleTimer(): void {
  if (idleTimer !== null) {
    clearTimeout(idleTimer);
    idleTimer = null;
  }
  if (pageHideHandler !== null) {
    if (typeof window !== "undefined") {
      window.removeEventListener("pagehide", pageHideHandler);
    }
    pageHideHandler = null;
  }
}

function readSafeModeQuery(env: WatchdogEnv): boolean {
  const search =
    env.search ?? (typeof window !== "undefined" ? window.location.search : "");
  try {
    const value = new URLSearchParams(search).get(SAFE_MODE_QUERY_PARAM);
    return value === "1" || value === "true";
  } catch {
    return false;
  }
}

export function clearExtensionBootMarker(env: WatchdogEnv = {}): void {
  cancelIdleTimer();
  pageFailures = 0;
  try {
    getStorage(env)?.removeItem(EXT_BOOT_STORAGE_KEY);
  } catch {
    // ignore
  }
}

/**
 * Decides whether this start must run in safe mode and arms the boot marker
 * when extensions are about to be loaded. The marker is inspected only on the
 * first call per document; later calls (locale change, theme reload) re-arm
 * the marker with the same failure count without counting a failure.
 */
export function resolveExtensionBoot(
  env: WatchdogEnv = {},
): ExtensionBootDecision {
  cancelIdleTimer();

  if (!pageDecision) {
    if (readSafeModeQuery(env)) {
      pageDecision = { safeMode: true, reason: "query", failures: 0 };
    } else {
      const marker = readMarker(env);
      // A young marker is a quick reload / in-and-out, not a hang: keep the
      // count unchanged instead of advancing it.
      const age = marker ? (env.now ?? Date.now)() - marker.ts : 0;
      const failures = marker
        ? marker.failures + (age > EXT_BOOT_MIN_FAILURE_AGE_MS ? 1 : 0)
        : 0;
      pageFailures = failures;
      if (failures >= EXT_BOOT_FAILURE_THRESHOLD) {
        pageDecision = { safeMode: true, reason: "watchdog", failures };
        // Persist the incremented count so the tab stays in safe mode on reload
        // until the user explicitly retries.
        writeMarker(env, failures);
      } else {
        pageDecision = { safeMode: false, failures };
      }
    }
  }

  if (!pageDecision.safeMode) {
    writeMarker(env, pageFailures);
  }
  return pageDecision;
}

/**
 * Marks the extension boot as finished. When no load timed out the marker is
 * cleared after the page has been idle for `EXT_BOOT_IDLE_CLEAR_MS`; a timeout
 * keeps the marker so repeated hangs escalate into safe mode.
 */
export function completeExtensionBoot(
  options: { timedOut?: boolean; idleMs?: number } & WatchdogEnv = {},
): void {
  cancelIdleTimer();
  if (options.timedOut) {
    return;
  }
  idleTimer = setTimeout(() => {
    idleTimer = null;
    clearExtensionBootMarker(options);
  }, options.idleMs ?? EXT_BOOT_IDLE_CLEAR_MS);
  // The workbench rendered fine: leaving before the idle window must not leave
  // a marker behind that a later quick visit would count as a failed boot.
  if (typeof window !== "undefined") {
    pageHideHandler = () => {
      pageHideHandler = null;
      clearExtensionBootMarker(options);
    };
    window.addEventListener("pagehide", pageHideHandler, { once: true });
  }
}

/** Called when the server reports safe mode: nothing is loaded, so nothing can hang. */
export function noteServerSafeMode(env: WatchdogEnv = {}): void {
  clearExtensionBootMarker(env);
}

/** Leaves safe mode: clears the marker and reloads without `?safe_mode=`. */
export function exitSafeModeAndReload(env: WatchdogEnv = {}): void {
  clearExtensionBootMarker(env);
  pageDecision = null;
  if (typeof window === "undefined") return;
  const url = new URL(window.location.href);
  const hadParam = url.searchParams.has(SAFE_MODE_QUERY_PARAM);
  url.searchParams.delete(SAFE_MODE_QUERY_PARAM);
  if (hadParam) {
    window.location.assign(`${url.pathname}${url.search}${url.hash}`);
  } else {
    window.location.reload();
  }
}

export function resetExtensionWatchdogForTests(): void {
  cancelIdleTimer();
  pageDecision = null;
  pageFailures = 0;
}
