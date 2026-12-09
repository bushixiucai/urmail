import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";

export type ThemeMode = "light" | "dark" | "system";
export type ResolvedTheme = "light" | "dark";
export const THEME_STORAGE_KEY = "urmail.theme";
const mediaQuery = "(prefers-color-scheme: dark)";

const validMode = (value: string | null): ThemeMode =>
  value === "light" || value === "dark" || value === "system"
    ? value
    : "system";

function storedMode(): ThemeMode {
  try {
    return validMode(window.localStorage.getItem(THEME_STORAGE_KEY));
  } catch {
    return "system";
  }
}

function getSystemPrefersDark(): boolean {
  try {
    return Boolean(window.matchMedia?.(mediaQuery)?.matches);
  } catch {
    return false;
  }
}

const ThemeContext = createContext<{
  mode: ThemeMode;
  setMode: (mode: ThemeMode) => void;
  resolvedTheme: ResolvedTheme;
} | null>(null);

function applyThemeToDocument(
  dark: boolean,
  suppressTransitions: boolean,
  rafRef: { current: number | null },
): void {
  const root = document.documentElement;
  if (suppressTransitions) {
    if (
      rafRef.current !== null &&
      typeof window.cancelAnimationFrame === "function"
    ) {
      window.cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
    root.classList.add("theme-switching");
  }
  root.classList.toggle("dark", dark);
  root.style.colorScheme = dark ? "dark" : "light";
  if (suppressTransitions) {
    void root.offsetHeight;
    if (typeof window.requestAnimationFrame === "function") {
      rafRef.current = window.requestAnimationFrame(() => {
        rafRef.current = null;
        root.classList.remove("theme-switching");
      });
    } else {
      root.classList.remove("theme-switching");
    }
  }
}

// Appearance is a device preference; no mailbox or tenant data is persisted.
export function ThemeProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(storedMode);
  const [systemDark, setSystemDark] = useState<boolean>(getSystemPrefersDark);
  const rafRef = useRef<number | null>(null);
  const mountedRef = useRef(false);

  const setMode = useCallback((next: ThemeMode) => {
    const nextDark =
      next === "dark" || (next === "system" && getSystemPrefersDark());
    applyThemeToDocument(nextDark, true, rafRef);
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, next);
    } catch {
      // The in-memory preference also works with storage disabled.
    }
    setModeState(next);
  }, []);

  useEffect(() => {
    const media = window.matchMedia?.(mediaQuery);
    const syncMedia = () => {
      setSystemDark(Boolean(media?.matches));
    };
    syncMedia();
    media?.addEventListener("change", syncMedia);
    return () => media?.removeEventListener("change", syncMedia);
  }, []);

  const resolvedTheme: ResolvedTheme =
    mode === "dark" || (mode === "system" && systemDark) ? "dark" : "light";

  useLayoutEffect(() => {
    const dark = resolvedTheme === "dark";
    const root = document.documentElement;
    const desiredScheme = dark ? "dark" : "light";
    const alreadySynced =
      root.classList.contains("dark") === dark &&
      root.style.colorScheme === desiredScheme;
    if (!alreadySynced) {
      applyThemeToDocument(dark, mountedRef.current, rafRef);
    }
    mountedRef.current = true;
  }, [resolvedTheme]);

  useEffect(() => {
    return () => {
      if (
        rafRef.current !== null &&
        typeof window.cancelAnimationFrame === "function"
      ) {
        window.cancelAnimationFrame(rafRef.current);
      }
      document.documentElement.classList.remove("theme-switching");
    };
  }, []);

  useEffect(() => {
    const sync = (event: StorageEvent) => {
      if (event.key === THEME_STORAGE_KEY || event.key === null) {
        setModeState(validMode(event.newValue));
      }
    };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);

  const value = useMemo(
    () => ({ mode, setMode, resolvedTheme }),
    [mode, setMode, resolvedTheme],
  );
  return (
    <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
  );
}

export function useThemeMode() {
  const value = useContext(ThemeContext);
  if (!value) throw new Error("useThemeMode must be inside ThemeProvider");
  return value;
}

export function useOptionalThemeMode() {
  return useContext(ThemeContext);
}
