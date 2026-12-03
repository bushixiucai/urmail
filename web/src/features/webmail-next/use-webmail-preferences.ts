// web/src/features/webmail-next/use-webmail-preferences.ts
import { useState, useCallback, useEffect } from "react";
import type { DensityMode, SplitViewMode } from "./types";

export type VellumThemeMode = "light" | "dark" | "system";
export type DesktopLayoutMode = "split" | "list";
export type ReadMarkDelay = "5s" | "instant" | "manual";
export type UndoSendDelay = 0 | 5 | 10 | 30;

const DENSITY_KEY = "urmail.webmail.density";
const SPLIT_MODE_KEY = "urmail.webmail.split_mode";
const THEME_KEY = "urmail.webmail.theme";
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

export function useWebmailPreferences() {
  const [density, setDensityState] = useState<DensityMode>(() => {
    return (readStorage(DENSITY_KEY) as DensityMode) || "compact";
  });
  const [hasExplicitDensity, setHasExplicitDensity] = useState<boolean>(
    () => readStorage(DENSITY_KEY) != null,
  );
  const [splitMode, setSplitModeState] = useState<SplitViewMode>(() => {
    return (readStorage(SPLIT_MODE_KEY) as SplitViewMode) || "vertical";
  });
  const [themeMode, setThemeModeState] = useState<VellumThemeMode>(() => {
    return (readStorage(THEME_KEY) as VellumThemeMode) || "light";
  });
  const [mailPaperLight, setMailPaperLightState] = useState<boolean>(() => {
    const raw = readStorage(PAPER_LIGHT_KEY);
    return raw == null ? true : raw === "1";
  });
  const [desktopLayout, setDesktopLayoutState] = useState<DesktopLayoutMode>(
    () => (readStorage(DESKTOP_LAYOUT_KEY) as DesktopLayoutMode) || "split",
  );
  const [listWidth, setListWidthState] = useState<number>(() => {
    const n = Number(readStorage(LIST_WIDTH_KEY));
    return Number.isFinite(n) && n >= 280 && n <= 560 ? n : 360;
  });
  const [readMarkDelay, setReadMarkDelayState] = useState<ReadMarkDelay>(() => {
    const stored = readStorage(READ_MARK_DELAY_KEY);
    return stored === "instant" || stored === "manual" ? stored : "5s";
  });
  const [undoSendDelay, setUndoSendDelayState] = useState<UndoSendDelay>(() => {
    const raw = Number(readStorage(UNDO_SEND_DELAY_KEY) ?? "5");
    return raw === 0 || raw === 5 || raw === 10 || raw === 30 ? raw : 5;
  });

  const setDensity = useCallback((mode: DensityMode) => {
    setDensityState(mode);
    setHasExplicitDensity(true);
    writeStorage(DENSITY_KEY, mode);
  }, []);

  const setSplitMode = useCallback((mode: SplitViewMode) => {
    setSplitModeState(mode);
    writeStorage(SPLIT_MODE_KEY, mode);
  }, []);

  const setThemeMode = useCallback((mode: VellumThemeMode) => {
    setThemeModeState(mode);
    writeStorage(THEME_KEY, mode);
  }, []);

  const setMailPaperLight = useCallback((value: boolean) => {
    setMailPaperLightState(value);
    writeStorage(PAPER_LIGHT_KEY, value ? "1" : "0");
  }, []);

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

  useEffect(() => {
    if (typeof window === "undefined") return;
    const apply = (dark: boolean) => {
      document.documentElement.classList.toggle("dark", dark);
    };
    if (themeMode === "dark") {
      apply(true);
      return;
    }
    if (themeMode === "light") {
      apply(false);
      return;
    }
    const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
    apply(Boolean(mq?.matches));
    if (!mq?.addEventListener) return;
    const onChange = (e: MediaQueryListEvent) => apply(e.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, [themeMode]);

  return {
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
