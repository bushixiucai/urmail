import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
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

// Appearance is a device preference; no mailbox or tenant data is persisted.
export function ThemeProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(storedMode);
  const [systemDark, setSystemDark] = useState<boolean>(getSystemPrefersDark);

  const setMode = useCallback((next: ThemeMode) => {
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

  useEffect(() => {
    const dark = resolvedTheme === "dark";
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.style.colorScheme = dark ? "dark" : "light";
  }, [resolvedTheme]);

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
