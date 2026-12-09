import { ThemeProvider } from "./theme-provider";
import { adaptCatalogue, adaptedCatalogueCache } from "./catalogue";
import { TooltipProvider } from "@/components/ui/tooltip";
import { Toaster } from "@/components/ui/toast";
import {
  createContext,
  startTransition,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import { request } from "@/lib/api/client";

/**
 * The message catalogue is served by the backend so that there is exactly one
 * copy of every translation. The frontend fetches it at start-up and falls
 * back to the key when a message is missing.
 */
export const FALLBACK_LOCALE = "zh-CN";
export const LOCALE_STORAGE_KEY = "urmail.locale";

interface I18nContextValue {
  locale: string;
  setLocale: (locale: string) => void;
}

function preferredLocale(): string {
  try {
    const stored = window.localStorage.getItem(LOCALE_STORAGE_KEY);
    if (stored) return stored;
    if (window.navigator.language.toLowerCase().startsWith("en")) return "en";
  } catch {
    // Ignore storage/security errors and use the default.
  }
  return FALLBACK_LOCALE;
}

const I18nContext = createContext<I18nContextValue | null>(null);

const inFlightCatalogueLoads = new Map<
  string,
  Promise<Record<string, string>>
>();

async function loadCatalogue(locale: string): Promise<Record<string, string>> {
  const cached = adaptedCatalogueCache.get(locale);
  if (cached) return cached;
  const inflight = inFlightCatalogueLoads.get(locale);
  if (inflight) return inflight;

  const task = (async () => {
    try {
      const response = await request<Record<string, string>>(
        `/api/v1/i18n/${encodeURIComponent(locale)}`,
        // A new UI bundle must validate even a fresh catalogue from an older release.
        { cache: "no-cache" },
      );
      const adapted = adaptCatalogue(response);
      if (Object.keys(adapted).length > 0) {
        adaptedCatalogueCache.set(locale, adapted);
      }
      return adapted;
    } catch {
      return {};
    } finally {
      inFlightCatalogueLoads.delete(locale);
    }
  })();

  inFlightCatalogueLoads.set(locale, task);
  return task;
}

export function I18nProvider({
  children,
  initialLocale = FALLBACK_LOCALE,
}: {
  children: ReactNode;
  initialLocale?: string;
}) {
  const [locale, setLocaleState] = useState(() =>
    initialLocale === FALLBACK_LOCALE ? preferredLocale() : initialLocale,
  );
  // Do not mount children before i18next has an instance. react-i18next's
  // useTranslation assumes i18n.options exists; rendering first led to a
  // crash on the first keystroke in the login form.
  const [ready, setReady] = useState(() => i18n.isInitialized);
  const switchSeqRef = useRef(0);

  const setLocale = useCallback((next: string) => {
    try {
      window.localStorage.setItem(LOCALE_STORAGE_KEY, next);
    } catch {
      // Storage is optional.
    }

    const seq = ++switchSeqRef.current;

    if (
      i18n.isInitialized &&
      (i18n.hasResourceBundle(next, "translation") ||
        adaptedCatalogueCache.has(next))
    ) {
      if (!i18n.hasResourceBundle(next, "translation")) {
        const cached = adaptedCatalogueCache.get(next);
        if (cached && Object.keys(cached).length > 0) {
          i18n.addResourceBundle(next, "translation", cached, true, true);
        }
      }
      startTransition(() => {
        setLocaleState(next);
        void i18n.changeLanguage(next);
      });
      return;
    }

    void (async () => {
      const catalogue = await loadCatalogue(next);
      if (seq !== switchSeqRef.current) return;

      if (!i18n.isInitialized) {
        await i18n.use(initReactI18next).init({
          lng: next,
          fallbackLng: FALLBACK_LOCALE,
          resources: { [next]: { translation: catalogue } },
          interpolation: { escapeValue: false },
        });
        if (seq !== switchSeqRef.current) return;
        setLocaleState(next);
        setReady(true);
        return;
      }

      if (Object.keys(catalogue).length > 0) {
        i18n.addResourceBundle(next, "translation", catalogue, true, true);
      }
      startTransition(() => {
        setLocaleState(next);
        void i18n.changeLanguage(next);
      });
    })();
  }, []);

  useEffect(() => {
    let cancelled = false;
    const seq = switchSeqRef.current;

    async function initInitialLocale() {
      if (
        i18n.isInitialized &&
        (i18n.hasResourceBundle(locale, "translation") ||
          adaptedCatalogueCache.has(locale))
      ) {
        if (!i18n.hasResourceBundle(locale, "translation")) {
          const cached = adaptedCatalogueCache.get(locale);
          if (cached && Object.keys(cached).length > 0) {
            i18n.addResourceBundle(locale, "translation", cached, true, true);
          }
        }
        if (i18n.language !== locale) {
          void i18n.changeLanguage(locale);
        }
        if (!cancelled) setReady(true);
        return;
      }

      const catalogue = await loadCatalogue(locale);
      if (cancelled || seq !== switchSeqRef.current) return;

      if (!i18n.isInitialized) {
        await i18n.use(initReactI18next).init({
          lng: locale,
          fallbackLng: FALLBACK_LOCALE,
          resources: { [locale]: { translation: catalogue } },
          interpolation: { escapeValue: false },
        });
        if (!cancelled) setReady(true);
        return;
      }

      if (Object.keys(catalogue).length > 0) {
        i18n.addResourceBundle(locale, "translation", catalogue, true, true);
      }
      void i18n.changeLanguage(locale);
      if (!cancelled) setReady(true);
    }

    void initInitialLocale();
    return () => {
      cancelled = true;
    };
    // Initial bootstrap only; subsequent switches are driven atomically by setLocale.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  useEffect(() => {
    if (!ready || typeof window === "undefined") return;
    const alt = locale.startsWith("en") ? "zh-CN" : "en";
    if (
      i18n.isInitialized &&
      i18n.hasResourceBundle(alt, "translation")
    ) {
      return;
    }
    let cancelled = false;
    const preload = () => {
      if (cancelled) return;
      void loadCatalogue(alt).then((catalogue) => {
        if (
          !cancelled &&
          i18n.isInitialized &&
          Object.keys(catalogue).length > 0 &&
          !i18n.hasResourceBundle(alt, "translation")
        ) {
          i18n.addResourceBundle(alt, "translation", catalogue, true, true);
        }
      });
    };
    const win = window as Window & {
      requestIdleCallback?: (cb: () => void) => number;
      cancelIdleCallback?: (id: number) => void;
    };
    if (typeof win.requestIdleCallback === "function") {
      const idleId = win.requestIdleCallback(preload);
      return () => {
        cancelled = true;
        win.cancelIdleCallback?.(idleId);
      };
    }
    const timer = window.setTimeout(preload, 1200);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [ready, locale]);
  const value = useMemo(() => ({ locale, setLocale }), [locale, setLocale]);

  return (
    <I18nContext.Provider value={value}>
      <ThemeProvider>
        <TooltipProvider delayDuration={250}>
          {ready ? (
            <>
              {children}
              <Toaster />
            </>
          ) : (
            <div
              aria-busy="true"
              className="min-h-screen flex items-center justify-center bg-background text-sm text-muted-foreground"
            >
              {locale.startsWith("en") ? "Loading…" : "加载中…"}
            </div>
          )}
        </TooltipProvider>
      </ThemeProvider>
    </I18nContext.Provider>
  );
}

export function useI18nLocale(): I18nContextValue {
  const context = useContext(I18nContext);
  if (!context) {
    throw new Error("useI18nLocale must be used inside I18nProvider");
  }
  return context;
}
