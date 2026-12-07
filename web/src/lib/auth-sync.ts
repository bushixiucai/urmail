export type AuthSyncEvent =
  | "admin:login"
  | "admin:logout"
  | "mailbox:login"
  | "mailbox:logout";

interface AuthSyncPayload {
  type: AuthSyncEvent;
  tabId: string;
  ts: number;
  seq: number;
}

const AUTH_SYNC_CHANNEL = "urmail-auth-sync";
const AUTH_SYNC_STORAGE_KEY = "urmail.auth-sync-event";

const TAB_ID =
  typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
    ? crypto.randomUUID()
    : `tab_${Math.random().toString(36).slice(2)}_${Date.now()}`;

let seqCounter = 0;

export function publishAuthSync(type: AuthSyncEvent): void {
  if (typeof window === "undefined") return;
  const payload: AuthSyncPayload = {
    type,
    tabId: TAB_ID,
    ts: Date.now(),
    seq: ++seqCounter,
  };
  if (typeof BroadcastChannel !== "undefined") {
    try {
      const ch = new BroadcastChannel(AUTH_SYNC_CHANNEL);
      ch.postMessage(payload);
      ch.close();
    } catch {
      // Ignore BroadcastChannel errors
    }
  }
  try {
    window.localStorage.setItem(AUTH_SYNC_STORAGE_KEY, JSON.stringify(payload));
  } catch {
    // Ignore storage quota/access errors
  }
}

export function subscribeAuthSync(
  handler: (type: AuthSyncEvent) => void,
): () => void {
  if (typeof window === "undefined") return () => {};
  const seen = new Set<string>();
  const dispatch = (raw: unknown) => {
    if (!raw || typeof raw !== "object") return;
    const p = raw as Partial<AuthSyncPayload>;
    if (!p.type || !p.tabId || p.tabId === TAB_ID) return;
    const dedupKey = `${p.tabId}:${p.ts ?? 0}:${p.seq ?? 0}:${p.type}`;
    if (seen.has(dedupKey)) return;
    seen.add(dedupKey);
    if (seen.size > 64) {
      const first = seen.values().next().value;
      if (first) seen.delete(first);
    }
    handler(p.type);
  };

  let ch: BroadcastChannel | null = null;
  if (typeof BroadcastChannel !== "undefined") {
    try {
      ch = new BroadcastChannel(AUTH_SYNC_CHANNEL);
      ch.onmessage = (ev: MessageEvent) => dispatch(ev.data);
    } catch {
      ch = null;
    }
  }

  const onStorage = (ev: StorageEvent) => {
    if (ev.key !== AUTH_SYNC_STORAGE_KEY || !ev.newValue) return;
    try {
      dispatch(JSON.parse(ev.newValue));
    } catch {
      // Ignore malformed JSON
    }
  };
  window.addEventListener("storage", onStorage);

  return () => {
    if (ch) {
      try {
        ch.close();
      } catch {
        // Ignore close error
      }
    }
    window.removeEventListener("storage", onStorage);
  };
}
