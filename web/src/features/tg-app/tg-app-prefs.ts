import { useCallback, useState } from "react";

export type LeftSwipeAction = "archive" | "delete";
export type DefaultStartupView = "default_mailbox" | "unified";

export interface TgAppPrefs {
  autoMarkRead: boolean;
  lightEmailPaperInDark: boolean;
  leftSwipeAction: LeftSwipeAction;
  defaultStartupView: DefaultStartupView;
}

const STORAGE_KEY = "urmail_tg_app_prefs_v1";

export const DEFAULT_TG_APP_PREFS: TgAppPrefs = {
  autoMarkRead: true,
  lightEmailPaperInDark: true,
  leftSwipeAction: "archive",
  defaultStartupView: "default_mailbox",
};

export function loadTgAppPrefs(): TgAppPrefs {
  if (typeof window === "undefined") return { ...DEFAULT_TG_APP_PREFS };
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return { ...DEFAULT_TG_APP_PREFS };
    const parsed = JSON.parse(raw) as Partial<TgAppPrefs>;
    return {
      autoMarkRead:
        typeof parsed.autoMarkRead === "boolean"
          ? parsed.autoMarkRead
          : DEFAULT_TG_APP_PREFS.autoMarkRead,
      lightEmailPaperInDark:
        typeof parsed.lightEmailPaperInDark === "boolean"
          ? parsed.lightEmailPaperInDark
          : DEFAULT_TG_APP_PREFS.lightEmailPaperInDark,
      leftSwipeAction:
        parsed.leftSwipeAction === "delete" ? "delete" : "archive",
      defaultStartupView:
        parsed.defaultStartupView === "unified" ? "unified" : "default_mailbox",
    };
  } catch {
    return { ...DEFAULT_TG_APP_PREFS };
  }
}

export function saveTgAppPrefs(patch: Partial<TgAppPrefs>): TgAppPrefs {
  const next: TgAppPrefs = {
    ...loadTgAppPrefs(),
    ...patch,
  };
  if (typeof window !== "undefined") {
    try {
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
    } catch {
      // ignore storage quota errors
    }
  }
  return next;
}

export function useTgAppPrefs(): [
  TgAppPrefs,
  (patch: Partial<TgAppPrefs>) => void,
] {
  const [prefs, setPrefs] = useState<TgAppPrefs>(() => loadTgAppPrefs());

  const updatePrefs = useCallback((patch: Partial<TgAppPrefs>) => {
    setPrefs((prev) => {
      const next: TgAppPrefs = { ...prev, ...patch };
      if (typeof window !== "undefined") {
        try {
          window.localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
        } catch {
          // ignore storage quota errors
        }
      }
      return next;
    });
  }, []);

  return [prefs, updatePrefs];
}
