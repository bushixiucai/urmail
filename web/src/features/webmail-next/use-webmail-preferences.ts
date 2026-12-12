// web/src/features/webmail-next/use-webmail-preferences.ts
import { useState, useCallback, useEffect, useRef } from "react";
import { useThemeMode, type ThemeMode } from "@/app/theme-provider";
import { useWorkspaceTheme } from "@/features/workspace/workspace-theme-context";
import {
  getMailboxAddress,
  getMailboxToken,
} from "@/features/webmail/mailbox-api";
import { getCSRFToken } from "@/lib/api/client";
import type { DensityMode, SplitViewMode } from "./types";

export type DesktopLayoutMode = "split" | "list";
export type ReadMarkDelay = "5s" | "instant" | "manual";
export type UndoSendDelay = 0 | 5 | 10 | 30;

export const HIGH_CONTRAST_SUPPLEMENT_ID = "builtin-high-contrast";

export interface UserAppearanceSyncPayload {
  supplement_theme_ids?: string[];
  theme_mode?: ThemeMode;
  density?: DensityMode;
  split_mode?: SplitViewMode;
  mail_paper_light?: boolean;
  sidebar_mode?: "rail" | "expanded";
  pinned_apps?: string[];
  hidden_core_apps?: string[];
}

export interface UseWebmailPreferencesOptions {
  serverPreferences?: UserAppearanceSyncPayload | null;
  colorModeLocked?: boolean;
  colorModeDefault?: ThemeMode;
  /** Override auth check; defaults to active mailbox token or address. */
  authenticated?: boolean;
  /** When true, fetches GET /api/v1/mailbox/preferences/appearance on mount. */
  fetchOnMount?: boolean;
}

const APPEARANCE_ENDPOINT = "/api/v1/mailbox/preferences/appearance";
const SYNC_DEBOUNCE_MS = 300;

const HIGH_CONTRAST_KEY = "urmail.webmail.high_contrast";
const DENSITY_KEY = "urmail.webmail.density";
const SPLIT_MODE_KEY = "urmail.webmail.split_mode";
const PAPER_LIGHT_KEY = "urmail.webmail.paper_light";
const DESKTOP_LAYOUT_KEY = "urmail.webmail.desktop_layout";
const LIST_WIDTH_KEY = "urmail.webmail.list_width";
const READ_MARK_DELAY_KEY = "urmail.webmail.read_mark_delay";
const UNDO_SEND_DELAY_KEY = "urmail.webmail.undo_send_delay";

function readStorage(key: string): string | null {
  if (typeof window === "undefined") return null;
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeStorage(key: string, value: string): void {
  if (typeof window === "undefined") return;
  try {
    localStorage.setItem(key, value);
  } catch {
    // ignore storage quota errors
  }
}

function isDensityMode(value: unknown): value is DensityMode {
  return (
    value === "comfortable" || value === "compact" || value === "list_only"
  );
}

function isSplitViewMode(value: unknown): value is SplitViewMode {
  return value === "vertical" || value === "horizontal" || value === "none";
}

function isThemeMode(value: unknown): value is ThemeMode {
  return value === "light" || value === "dark" || value === "system";
}

function buildAuthHeaders(jsonBody = false): Record<string, string> {
  const headers: Record<string, string> = {
    Accept: "application/json",
  };
  if (jsonBody) {
    headers["Content-Type"] = "application/json";
  }
  const token = getMailboxToken();
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  const csrf = getCSRFToken();
  if (csrf) {
    headers["X-CSRF-Token"] = csrf;
  }
  return headers;
}

async function sendAppearancePatch(
  payload: UserAppearanceSyncPayload,
): Promise<void> {
  if (typeof fetch !== "function") return;
  try {
    await fetch(APPEARANCE_ENDPOINT, {
      method: "PATCH",
      credentials: "include",
      headers: buildAuthHeaders(true),
      body: JSON.stringify(payload),
    });
  } catch {
    // Swallow network errors gracefully so unit tests without backend mocks never break.
  }
}

export function useWebmailPreferences(options?: UseWebmailPreferencesOptions) {
  const workspaceTheme = useWorkspaceTheme();
  const patchUserPreferences = workspaceTheme?.patchUserPreferences;
  const colorModeLocked = Boolean(options?.colorModeLocked);
  const colorModeDefault = options?.colorModeDefault;
  const isAuthenticated =
    options?.authenticated ?? Boolean(getMailboxToken() || getMailboxAddress());

  const [highContrast, setHighContrastState] = useState<boolean>(
    () => readStorage(HIGH_CONTRAST_KEY) === "1",
  );
  const [density, setDensityState] = useState<DensityMode>(() => {
    const raw = readStorage(DENSITY_KEY);
    return isDensityMode(raw) ? raw : "compact";
  });
  const [hasExplicitDensity, setHasExplicitDensity] = useState<boolean>(
    () => readStorage(DENSITY_KEY) != null,
  );
  const [splitMode, setSplitModeState] = useState<SplitViewMode>(() => {
    const raw = readStorage(SPLIT_MODE_KEY);
    return isSplitViewMode(raw) ? raw : "vertical";
  });
  const { mode: rawThemeMode, setMode: setRawThemeMode } = useThemeMode();
  const themeMode: ThemeMode =
    colorModeLocked && colorModeDefault ? colorModeDefault : rawThemeMode;

  const [mailPaperLight, setMailPaperLightState] = useState<boolean>(() => {
    const raw = readStorage(PAPER_LIGHT_KEY);
    return raw == null ? true : raw === "1";
  });
  const [desktopLayout, setDesktopLayoutState] = useState<DesktopLayoutMode>(
    () => (readStorage(DESKTOP_LAYOUT_KEY) as DesktopLayoutMode) || "split",
  );
  const [listWidth, setListWidthState] = useState<number>(() => {
    const n = Number(readStorage(LIST_WIDTH_KEY));
    return Number.isFinite(n) && n >= 280 && n <= 560 ? n : 336;
  });
  const [readMarkDelay, setReadMarkDelayState] = useState<ReadMarkDelay>(() => {
    const stored = readStorage(READ_MARK_DELAY_KEY);
    return stored === "5s" || stored === "manual" ? stored : "instant";
  });
  const [undoSendDelay, setUndoSendDelayState] = useState<UndoSendDelay>(() => {
    const raw = Number(readStorage(UNDO_SEND_DELAY_KEY) ?? "5");
    return raw === 0 || raw === 5 || raw === 10 || raw === 30 ? raw : 5;
  });

  const [dirtyVersion, setDirtyVersion] = useState(0);
  const debounceTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const latestRef = useRef({
    highContrast,
    themeMode,
    density,
    splitMode,
    mailPaperLight,
  });
  latestRef.current = {
    highContrast,
    themeMode,
    density,
    splitMode,
    mailPaperLight,
  };

  useEffect(() => {
    if (
      colorModeLocked &&
      colorModeDefault &&
      rawThemeMode !== colorModeDefault
    ) {
      setRawThemeMode(colorModeDefault);
    }
  }, [colorModeLocked, colorModeDefault, rawThemeMode, setRawThemeMode]);

  const hydrateFromServer = useCallback(
    (prefs: UserAppearanceSyncPayload | null | undefined) => {
      if (!prefs || typeof prefs !== "object") return;

      if (Array.isArray(prefs.supplement_theme_ids)) {
        const nextHighContrast = prefs.supplement_theme_ids.includes(
          HIGH_CONTRAST_SUPPLEMENT_ID,
        );
        setHighContrastState(nextHighContrast);
        latestRef.current.highContrast = nextHighContrast;
        writeStorage(HIGH_CONTRAST_KEY, nextHighContrast ? "1" : "0");
      }

      if (!colorModeLocked && isThemeMode(prefs.theme_mode)) {
        if (latestRef.current.themeMode !== prefs.theme_mode) {
          setRawThemeMode(prefs.theme_mode);
          latestRef.current.themeMode = prefs.theme_mode;
        }
      }

      if (isDensityMode(prefs.density)) {
        setDensityState(prefs.density);
        setHasExplicitDensity(true);
        latestRef.current.density = prefs.density;
        writeStorage(DENSITY_KEY, prefs.density);
      }

      if (isSplitViewMode(prefs.split_mode)) {
        setSplitModeState(prefs.split_mode);
        latestRef.current.splitMode = prefs.split_mode;
        writeStorage(SPLIT_MODE_KEY, prefs.split_mode);
      }

      if (typeof prefs.mail_paper_light === "boolean") {
        setMailPaperLightState(prefs.mail_paper_light);
        latestRef.current.mailPaperLight = prefs.mail_paper_light;
        writeStorage(PAPER_LIGHT_KEY, prefs.mail_paper_light ? "1" : "0");
      }
    },
    [colorModeLocked, setRawThemeMode],
  );

  const lastHydratedRef = useRef<string | null>(null);
  useEffect(() => {
    if (!options?.serverPreferences) return;
    const serialized = JSON.stringify(options.serverPreferences);
    if (serialized === lastHydratedRef.current) return;
    lastHydratedRef.current = serialized;
    hydrateFromServer(options.serverPreferences);
  }, [options?.serverPreferences, hydrateFromServer]);

  useEffect(() => {
    if (
      !options?.fetchOnMount ||
      !isAuthenticated ||
      typeof fetch !== "function"
    ) {
      return;
    }
    let cancelled = false;
    const controller =
      typeof AbortController === "function" ? new AbortController() : null;
    void fetch(APPEARANCE_ENDPOINT, {
      method: "GET",
      credentials: "include",
      headers: buildAuthHeaders(false),
      signal: controller?.signal,
    })
      .then(async (res) => {
        if (!res || !res.ok || cancelled) return;
        const data = (await res.json()) as
          | UserAppearanceSyncPayload
          | { preferences?: UserAppearanceSyncPayload | null }
          | null;
        if (!cancelled && data && typeof data === "object") {
          const prefs: UserAppearanceSyncPayload | null | undefined =
            "preferences" in data
              ? (data as { preferences?: UserAppearanceSyncPayload | null })
                  .preferences
              : (data as UserAppearanceSyncPayload);
          if (prefs) {
            hydrateFromServer(prefs);
          }
        }
      })
      .catch(() => {
        // Swallow network errors gracefully.
      });
    return () => {
      cancelled = true;
      controller?.abort();
    };
  }, [options?.fetchOnMount, isAuthenticated, hydrateFromServer]);

  useEffect(() => {
    if (dirtyVersion === 0 || !isAuthenticated) return;
    if (debounceTimerRef.current) {
      clearTimeout(debounceTimerRef.current);
    }
    debounceTimerRef.current = setTimeout(() => {
      debounceTimerRef.current = null;
      const cur = latestRef.current;
      void sendAppearancePatch({
        supplement_theme_ids: cur.highContrast
          ? [HIGH_CONTRAST_SUPPLEMENT_ID]
          : [],
        theme_mode: cur.themeMode,
        density: cur.density,
        split_mode: cur.splitMode,
        mail_paper_light: cur.mailPaperLight,
      });
    }, SYNC_DEBOUNCE_MS);
    return () => {
      if (debounceTimerRef.current) {
        clearTimeout(debounceTimerRef.current);
        debounceTimerRef.current = null;
      }
    };
  }, [dirtyVersion, isAuthenticated]);

  const setThemeMode = useCallback(
    (mode: ThemeMode) => {
      if (colorModeLocked) return;
      setRawThemeMode(mode);
      latestRef.current.themeMode = mode;
      patchUserPreferences?.({ theme_mode: mode });
      setDirtyVersion((v) => v + 1);
    },
    [colorModeLocked, setRawThemeMode, patchUserPreferences],
  );

  const setDensity = useCallback(
    (mode: DensityMode) => {
      setDensityState(mode);
      setHasExplicitDensity(true);
      latestRef.current.density = mode;
      writeStorage(DENSITY_KEY, mode);
      patchUserPreferences?.({ density: mode });
      setDirtyVersion((v) => v + 1);
    },
    [patchUserPreferences],
  );

  const setSplitMode = useCallback(
    (mode: SplitViewMode) => {
      setSplitModeState(mode);
      latestRef.current.splitMode = mode;
      writeStorage(SPLIT_MODE_KEY, mode);
      patchUserPreferences?.({ split_mode: mode });
      setDirtyVersion((v) => v + 1);
    },
    [patchUserPreferences],
  );

  const setMailPaperLight = useCallback(
    (value: boolean) => {
      setMailPaperLightState(value);
      latestRef.current.mailPaperLight = value;
      writeStorage(PAPER_LIGHT_KEY, value ? "1" : "0");
      patchUserPreferences?.({ mail_paper_light: value });
      setDirtyVersion((v) => v + 1);
    },
    [patchUserPreferences],
  );

  const setHighContrast = useCallback(
    async (enabled: boolean): Promise<void> => {
      setHighContrastState(enabled);
      latestRef.current.highContrast = enabled;
      writeStorage(HIGH_CONTRAST_KEY, enabled ? "1" : "0");
      const nextSupplements = enabled ? [HIGH_CONTRAST_SUPPLEMENT_ID] : [];
      patchUserPreferences?.({ supplement_theme_ids: nextSupplements });
      if (debounceTimerRef.current) {
        clearTimeout(debounceTimerRef.current);
        debounceTimerRef.current = null;
      }
      if (!isAuthenticated) return;
      const cur = latestRef.current;
      await sendAppearancePatch({
        supplement_theme_ids: nextSupplements,
        theme_mode: cur.themeMode,
        density: cur.density,
        split_mode: cur.splitMode,
        mail_paper_light: cur.mailPaperLight,
      });
    },
    [isAuthenticated, patchUserPreferences],
  );

  const setDesktopLayout = useCallback((mode: DesktopLayoutMode) => {
    setDesktopLayoutState(mode);
    writeStorage(DESKTOP_LAYOUT_KEY, mode);
  }, []);

  const setListWidth = useCallback((width: number) => {
    const clamped = Math.max(280, Math.min(560, Math.round(width)));
    setListWidthState(clamped);
    writeStorage(LIST_WIDTH_KEY, String(clamped));
  }, []);

  const setReadMarkDelay = useCallback((delay: ReadMarkDelay) => {
    setReadMarkDelayState(delay);
    writeStorage(READ_MARK_DELAY_KEY, delay);
  }, []);

  const setUndoSendDelay = useCallback((delay: UndoSendDelay) => {
    setUndoSendDelayState(delay);
    writeStorage(UNDO_SEND_DELAY_KEY, String(delay));
    window.dispatchEvent(new Event(UNDO_SEND_DELAY_KEY));
  }, []);

  useEffect(() => {
    const sync = () => {
      const value = Number(readStorage(UNDO_SEND_DELAY_KEY) ?? "5");
      if (value === 0 || value === 5 || value === 10 || value === 30)
        setUndoSendDelayState(value);
    };
    window.addEventListener(UNDO_SEND_DELAY_KEY, sync);
    window.addEventListener("storage", sync);
    return () => {
      window.removeEventListener(UNDO_SEND_DELAY_KEY, sync);
      window.removeEventListener("storage", sync);
    };
  }, []);

  useEffect(() => {
    document.documentElement.classList.remove(
      "density-compact",
      "density-comfortable",
      "density-list_only",
    );
    document.documentElement.classList.add(`density-${density}`);
  }, [density]);

  return {
    highContrast,
    setHighContrast,
    hydrateFromServer,
    density,
    setDensity,
    hasExplicitDensity,
    splitMode,
    setSplitMode,
    themeMode,
    setThemeMode,
    mailPaperLight,
    setMailPaperLight,
    desktopLayout,
    setDesktopLayout,
    listWidth,
    setListWidth,
    readMarkDelay,
    setReadMarkDelay,
    undoSendDelay,
    setUndoSendDelay,
  };
}
