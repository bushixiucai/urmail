import { clearApiEtagCache } from "@/lib/api/client";
import { publishAuthSync } from "@/lib/auth-sync";

const MAILBOX_TOKEN_KEY = "urmail.mailbox-token";
const MAILBOX_ADDRESS_KEY = "urmail.mailbox-address";
const MAILBOX_EXPIRES_KEY = "urmail.mailbox-expires";

export interface MailboxSession {
  token: string;
  expires_at: string;
  address: string;
}

const MAILBOX_PRIVATE_KEY = "urmail.mailbox-private-tab";
const mailboxSessionKeys = [
  MAILBOX_ADDRESS_KEY,
  MAILBOX_EXPIRES_KEY,
  MAILBOX_TOKEN_KEY,
] as const;

function removeStoredMailboxSession(storage: Storage): void {
  for (const key of mailboxSessionKeys) storage.removeItem(key);
}

type ExpiredMailboxSession = { address: string; remembered: boolean };
let expiredSession: ExpiredMailboxSession | null = null;
let rejectedSharedAddress: string | null = null;
let inMemoryMailboxToken: string | null = null;
let inMemoryMailboxAddress: string | null = null;
let inMemoryMailboxExpiresAt: string | null = null;
let inMemoryPrivateTab = false;
// Remember which shared account owns this mounted workbench. An unrelated
// sign-in in another tab must never attach its session to the old account's UI.
let sharedOwner: string | null = null;
let sessionSubscribers = 0;

function getMailboxStorageItem(key: string): string | null {
  if (typeof window === "undefined" || expiredSession) return null;
  if (key === MAILBOX_TOKEN_KEY) return inMemoryMailboxToken;
  try {
    if (inMemoryPrivateTab && key === MAILBOX_ADDRESS_KEY) {
      return inMemoryMailboxAddress;
    }
    if (inMemoryPrivateTab && key === MAILBOX_EXPIRES_KEY) {
      return inMemoryMailboxExpiresAt;
    }
    if (window.sessionStorage.getItem(MAILBOX_ADDRESS_KEY)) {
      return window.sessionStorage.getItem(key);
    }
    if (window.sessionStorage.getItem(MAILBOX_PRIVATE_KEY)) return null;
    const shared = window.localStorage;
    if (
      sharedOwner &&
      shared.getItem(MAILBOX_ADDRESS_KEY)?.toLowerCase() !== sharedOwner
    )
      return null;
    return shared.getItem(key);
  } catch {
    if (key === MAILBOX_ADDRESS_KEY) return inMemoryMailboxAddress;
    if (key === MAILBOX_EXPIRES_KEY) return inMemoryMailboxExpiresAt;
    return null;
  }
}

export function getMailboxToken(): string | null {
  if (expiredSession) return null;
  return inMemoryMailboxToken;
}

export function getMailboxAddress(): string | null {
  if (expiredSession) return null;
  return getMailboxStorageItem(MAILBOX_ADDRESS_KEY) ?? inMemoryMailboxAddress;
}

export function getMailboxExpiresAt(): string | null {
  if (expiredSession) return null;
  return getMailboxStorageItem(MAILBOX_EXPIRES_KEY) ?? inMemoryMailboxExpiresAt;
}

export function setMailboxSession(
  session: MailboxSession,
  remember = true,
): void {
  inMemoryMailboxToken = session.token || null;
  inMemoryMailboxAddress = session.address || null;
  inMemoryMailboxExpiresAt = session.expires_at || null;
  inMemoryPrivateTab = !remember;
  if (typeof window === "undefined") return;
  const tab = window.sessionStorage;
  const target = remember ? window.localStorage : tab;
  let previousPrivate: string | null = null;
  let previous: [string | null, string | null] = [null, null];
  try {
    previousPrivate = tab.getItem(MAILBOX_PRIVATE_KEY);
    previous = [
      target.getItem(MAILBOX_ADDRESS_KEY),
      target.getItem(MAILBOX_EXPIRES_KEY),
    ];
    // Never persist bearer tokens to localStorage or sessionStorage (O-06).
    window.localStorage.removeItem(MAILBOX_TOKEN_KEY);
    window.sessionStorage.removeItem(MAILBOX_TOKEN_KEY);
    target.setItem(MAILBOX_ADDRESS_KEY, session.address);
    target.setItem(MAILBOX_EXPIRES_KEY, session.expires_at);
    if (!remember) tab.setItem(MAILBOX_PRIVATE_KEY, "1");
    if (remember) {
      removeStoredMailboxSession(tab);
      tab.removeItem(MAILBOX_PRIVATE_KEY);
    }
  } catch (error) {
    inMemoryMailboxToken = null;
    inMemoryMailboxAddress = null;
    inMemoryMailboxExpiresAt = null;
    const metaKeys = [MAILBOX_ADDRESS_KEY, MAILBOX_EXPIRES_KEY] as const;
    for (const [i, key] of metaKeys.entries()) {
      if (target.getItem(key) === previous[i]) continue;
      if (previous[i] === null) target.removeItem(key);
      else target.setItem(key, previous[i]);
    }
    if (tab.getItem(MAILBOX_PRIVATE_KEY) !== previousPrivate) {
      if (previousPrivate === null) tab.removeItem(MAILBOX_PRIVATE_KEY);
      else tab.setItem(MAILBOX_PRIVATE_KEY, previousPrivate);
    }
    throw error;
  }
  if (!remember) {
    try {
      const shared = window.localStorage;
      if (
        shared.getItem(MAILBOX_ADDRESS_KEY)?.toLowerCase() ===
        session.address.toLowerCase()
      )
        removeStoredMailboxSession(shared);
    } catch {
      // Private sessions also work with persistent storage disabled.
    }
  }
  sharedOwner =
    remember && sessionSubscribers ? session.address.toLowerCase() : null;
  restoreMailboxSession();
  publishAuthSync("mailbox:login");
}

/**
 * Extension-owned, user-scoped localStorage keys. Extensions must keep their
 * per-user data under `urmail.ext.<id>.*` or `plugin:<id>:*` so that sign-out
 * can purge it generically instead of the core special-casing a plugin.
 */
export function isExtensionScopedStorageKey(key: string): boolean {
  return key.startsWith("urmail.ext.") || key.startsWith("plugin:");
}

function clearUserScopedStorage(): void {
  if (typeof window === "undefined") return;
  lastSessionReturnTo = null;
  try {
    window.sessionStorage.removeItem(SESSION_RETURN_TO_KEY);
    const sessionKeysToRemove: string[] = [];
    for (let i = 0; i < window.sessionStorage.length; i += 1) {
      const k = window.sessionStorage.key(i);
      if (
        k &&
        (k.startsWith("urmail.webmail.list-scroll:") ||
          k.startsWith("urmail.metadata-import."))
      ) {
        sessionKeysToRemove.push(k);
      }
    }
    for (const k of sessionKeysToRemove) {
      window.sessionStorage.removeItem(k);
    }
  } catch {
    // Ignore storage errors
  }
  try {
    const localKeysToRemove: string[] = [];
    for (let i = 0; i < window.localStorage.length; i += 1) {
      const k = window.localStorage.key(i);
      if (
        k &&
        (isExtensionScopedStorageKey(k) ||
          k === "urmail.webmail.active_draft" ||
          k.startsWith("urmail.webmail.draft") ||
          k.startsWith("urmail.contacts.dismissed"))
      ) {
        localKeysToRemove.push(k);
      }
    }
    for (const k of localKeysToRemove) {
      window.localStorage.removeItem(k);
    }
  } catch {
    // Ignore storage errors
  }
}

export function clearMailboxSession({
  silent = false,
}: { silent?: boolean } = {}): void {
  inMemoryMailboxToken = null;
  inMemoryMailboxAddress = null;
  inMemoryMailboxExpiresAt = null;
  clearApiEtagCache();
  clearUserScopedStorage();
  if (typeof window === "undefined") return;
  try {
    const tab = window.sessionStorage;
    const privateAddress =
      tab.getItem(MAILBOX_ADDRESS_KEY) || expiredSession?.address;
    const privateTab = Boolean(
      inMemoryPrivateTab ||
      tab.getItem(MAILBOX_PRIVATE_KEY) ||
      tab.getItem(MAILBOX_ADDRESS_KEY),
    );
    inMemoryPrivateTab = false;
    if (privateTab) tab.setItem(MAILBOX_PRIVATE_KEY, "1");
    removeStoredMailboxSession(tab);
    const shared = window.localStorage;
    shared.removeItem(MAILBOX_TOKEN_KEY);
    const sharedAddress = shared.getItem(MAILBOX_ADDRESS_KEY)?.toLowerCase();
    if (
      !sharedAddress ||
      (privateTab
        ? privateAddress?.toLowerCase() === sharedAddress
        : !sharedOwner || sharedOwner === sharedAddress)
    )
      removeStoredMailboxSession(shared);
  } catch {
    // Ignore storage errors
  }
  if (!silent) {
    publishAuthSync("mailbox:logout");
  }
}

export async function hydrateMailboxSession(): Promise<boolean> {
  if (hasMailboxSession()) return true;
  if (typeof window === "undefined" || typeof fetch === "undefined") {
    return false;
  }
  try {
    const res = await fetch("/api/v1/mailbox/me", {
      credentials: "include",
      headers: { Accept: "application/json" },
    });
    if (!res.ok) return false;
    const data = (await res.json()) as { address?: string };
    const address =
      typeof data?.address === "string" ? data.address.trim() : "";
    if (!address) return false;
    inMemoryMailboxAddress = address;
    try {
      window.sessionStorage.setItem(MAILBOX_ADDRESS_KEY, address);
    } catch {
      // Ignore storage errors
    }
    return true;
  } catch {
    return false;
  }
}

/**
 * True only when a session exists AND its expires_at is still in the future.
 * A dead session is cleared here so pages fail fast to the login screen instead
 * of firing a burst of doomed requests.
 */
export function hasMailboxSession(): boolean {
  const token = getMailboxToken();
  const address = getMailboxAddress();
  if (!token && !address) return false;
  const expiresAt = getMailboxExpiresAt();
  if (!expiresAt) return true;
  const expiresMs = Date.parse(expiresAt);
  if (Number.isNaN(expiresMs)) return true;
  if (expiresMs <= Date.now()) {
    if (sessionSubscribers) {
      // This check may run during render. Publish after React commits.
      queueMicrotask(() => notifyMailboxSessionExpired(token));
    } else {
      clearMailboxSession();
    }
    return false;
  }
  return true;
}

/**
 * Session expiry must fire once per dead session: concurrent 401s (folders +
 * settings + quotes…) otherwise each trigger their own recovery path.
 *
 * FE recovery path (REVIEW-UX-001 / REVIEW-FE-008): the funnel no longer
 * hard-navigates. The default sink keeps the running UI alive, remembers the
 * route the user was on (`returnTo`) and broadcasts
 * `urmail:mailbox-session-expired` so a mounted banner can offer re-login;
 * a fresh sign-in then returns the user to that exact route. The indirection
 * exists so tests can observe expiry (jsdom's Location is unforgeable).
 */
export interface MailboxSessionExpiryInfo {
  /** Login route to navigate to. */
  loginPath: string;
  /** Route (path + search) the user was on when the session died. */
  returnTo: string;
}

export const MAILBOX_SESSION_RESTORED_EVENT = "urmail:mailbox-session-restored";
export const MAILBOX_SESSION_EXPIRED_EVENT = "urmail:mailbox-session-expired";
const SESSION_RETURN_TO_KEY = "urmail.webmail.session-return-to";

function currentRoutePath(): string {
  return `${window.location.pathname}${window.location.search}`;
}

function defaultSessionExpirySink(info: MailboxSessionExpiryInfo): void {
  try {
    window.sessionStorage.setItem(SESSION_RETURN_TO_KEY, info.returnTo);
  } catch {
    // Storage is optional; the in-memory copy below still feeds the banner.
  }
  window.dispatchEvent(
    new CustomEvent<MailboxSessionExpiryInfo>(MAILBOX_SESSION_EXPIRED_EVENT, {
      detail: info,
    }),
  );
}

let lastSessionReturnTo: string | null = null;
let sessionExpirySink: (info: MailboxSessionExpiryInfo) => void =
  defaultSessionExpirySink;

/** @internal test seam — swap the expiry sink for assertions. */
export function setMailboxSessionExpiryHandler(
  handler: ((info: MailboxSessionExpiryInfo) => void) | null,
): void {
  sessionExpirySink =
    handler ??
    ((info) => {
      defaultSessionExpirySink(info);
    });
}

/** Route to return to after re-login, when an expiry was observed. */
export function getLastSessionReturnTo(): string | null {
  if (lastSessionReturnTo) return lastSessionReturnTo;
  try {
    return window.sessionStorage.getItem(SESSION_RETURN_TO_KEY);
  } catch {
    return null;
  }
}

/** Whether the current mailbox session has already been declared dead. */
export function isMailboxSessionExpired(): boolean {
  return expiredSession !== null;
}

export function getExpiredMailboxSession() {
  return expiredSession;
}

function restoreMailboxSession(): void {
  expiredSession = null;
  rejectedSharedAddress = null;
  lastSessionReturnTo = null;
  try {
    window.sessionStorage.removeItem(SESSION_RETURN_TO_KEY);
  } catch {
    // The route also has an in-memory copy.
  }
  window.dispatchEvent(new Event(MAILBOX_SESSION_RESTORED_EVENT));
}

function expireMailboxSession(address: string, remembered: boolean): void {
  if (expiredSession) return;
  expiredSession = { address, remembered };
  inMemoryMailboxToken = null;
  const returnTo = currentRoutePath();
  if (returnTo === "/login" || returnTo === "/webmail/login") return;
  lastSessionReturnTo = returnTo;
  sessionExpirySink({ loginPath: "/login", returnTo });
}

export function notifyMailboxSessionExpired(requestToken: string | null): void {
  if (expiredSession) return;
  if (requestToken && requestToken !== getMailboxToken()) return;
  if (!requestToken && !getMailboxToken() && !getMailboxAddress()) return;
  const address = getMailboxAddress() || "";
  let hasSessionAddress = false;
  try {
    hasSessionAddress = Boolean(
      window.sessionStorage.getItem(MAILBOX_ADDRESS_KEY),
    );
  } catch {
    hasSessionAddress = false;
  }
  const remembered = !inMemoryPrivateTab && !hasSessionAddress;
  if (remembered && address) rejectedSharedAddress = address.toLowerCase();
  inMemoryMailboxToken = null;
  inMemoryMailboxAddress = null;
  inMemoryMailboxExpiresAt = null;
  // Lock the workbench even if the browser refuses to remove the dead session.
  try {
    if (!remembered) window.sessionStorage.setItem(MAILBOX_PRIVATE_KEY, "1");
    removeStoredMailboxSession(
      remembered ? window.localStorage : window.sessionStorage,
    );
  } catch {
    // The in-memory lock also blocks a session that could not be removed.
  }
  expireMailboxSession(address, remembered);
}

function reconcileSharedSession(): void {
  try {
    if (
      inMemoryPrivateTab ||
      window.sessionStorage.getItem(MAILBOX_ADDRESS_KEY) ||
      window.sessionStorage.getItem(MAILBOX_PRIVATE_KEY)
    )
      return;
    const shared = window.localStorage;
    const address = shared.getItem(MAILBOX_ADDRESS_KEY)?.toLowerCase();
    if (expiredSession) {
      const expires = Date.parse(shared.getItem(MAILBOX_EXPIRES_KEY) ?? "");
      if (
        expiredSession.remembered &&
        expiredSession.address.toLowerCase() === address &&
        address &&
        address !== rejectedSharedAddress &&
        expires > Date.now()
      ) {
        sharedOwner = address;
        restoreMailboxSession();
      }
    } else if (sharedOwner && (!address || address !== sharedOwner)) {
      expireMailboxSession(sharedOwner, true);
    } else if (address) {
      sharedOwner = address;
    }
  } catch {
    // Same-tab events remain available when shared storage is restricted.
  }
}

function onMailboxStorage(event: StorageEvent): void {
  if (
    event.storageArea === window.localStorage &&
    (event.key == null ||
      event.key === MAILBOX_ADDRESS_KEY ||
      event.key === MAILBOX_EXPIRES_KEY)
  )
    reconcileSharedSession();
}

export function subscribeMailboxSession(listener: () => void): () => void {
  window.addEventListener(MAILBOX_SESSION_EXPIRED_EVENT, listener);
  window.addEventListener(MAILBOX_SESSION_RESTORED_EVENT, listener);
  if (++sessionSubscribers === 1) {
    window.addEventListener("storage", onMailboxStorage);
    reconcileSharedSession();
  }
  return () => {
    window.removeEventListener(MAILBOX_SESSION_EXPIRED_EVENT, listener);
    window.removeEventListener(MAILBOX_SESSION_RESTORED_EVENT, listener);
    if (--sessionSubscribers === 0) {
      window.removeEventListener("storage", onMailboxStorage);
      sharedOwner = null;
    }
  };
}
