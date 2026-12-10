import { getCSRFToken } from "@/lib/api/client";
import { getMailboxToken } from "@/features/webmail/mailbox-api";

export type SidebarMode = "rail" | "expanded";

export const SIDEBAR_MODE_STORAGE_KEY = "urmail.workspace.sidebar_mode";
export const PINNED_APPS_STORAGE_KEY = "urmail.workspace.pinned_apps";
export const HIDDEN_CORE_APPS_STORAGE_KEY = "urmail.workspace.hidden_core_apps";

export function readStoredSidebarMode(): SidebarMode | null {
  if (typeof window === "undefined") return null;
  try {
    const val = window.localStorage.getItem(SIDEBAR_MODE_STORAGE_KEY);
    return val === "rail" || val === "expanded" ? val : null;
  } catch {
    return null;
  }
}

export function readStoredPinnedApps(): string[] | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(PINNED_APPS_STORAGE_KEY);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return null;
    return parsed.filter(
      (id): id is string => typeof id === "string" && id.trim().length > 0,
    );
  } catch {
    return null;
  }
}

export function readStoredHiddenCoreApps(): string[] {
  if (typeof window === "undefined") return [];
  try {
    const raw = window.localStorage.getItem(HIDDEN_CORE_APPS_STORAGE_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (id): id is string => typeof id === "string" && id.trim().length > 0,
    );
  } catch {
    return [];
  }
}

export function writeStorageValue(key: string, value: string): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // ignore storage quota errors
  }
}

/** Fire-and-forget persistence of appearance preferences for the signed-in user. */
export function persistAppearancePreference(
  payload: Record<string, unknown>,
  canPersist: boolean,
): void {
  if (typeof fetch !== "function" || !canPersist) return;
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    Accept: "application/json",
  };
  const token = getMailboxToken();
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  const csrf = getCSRFToken();
  if (csrf) headers["X-CSRF-Token"] = csrf;
  void fetch("/api/v1/mailbox/preferences/appearance", {
    method: "PATCH",
    credentials: "include",
    headers,
    body: JSON.stringify(payload),
  }).catch(() => {
    // localStorage already persisted the choice.
  });
}
