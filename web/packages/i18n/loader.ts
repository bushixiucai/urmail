import i18n from "i18next";
import { useCallback, useEffect, useSyncExternalStore } from "react";
import { useHookRegistry } from "@urmail/hooks";
import { adaptCatalogue } from "@/app/catalogue";

export type Textdomain = "core" | `plugin:${string}` | `theme:${string}`;

export interface LoadTextdomainOptions {
  /** Force a conditional HTTP revalidation using stored ETag if available. */
  revalidate?: boolean;
  /** Custom fetch implementation (defaults to globalThis.fetch). */
  fetcher?: typeof fetch;
}

interface CachedEntry {
  messages: Record<string, string>;
  etag?: string;
}

const textdomainCache = new Map<string, CachedEntry>();
const inFlightLoads = new Map<string, Promise<Record<string, string>>>();
const textdomainListeners = new Set<() => void>();
let textdomainVersion = 0;

function notifyTextdomainListeners(): void {
  textdomainVersion += 1;
  for (const listener of textdomainListeners) {
    try {
      listener();
    } catch {
      // ignore subscriber errors
    }
  }
}

export function subscribeTextdomains(listener: () => void): () => void {
  textdomainListeners.add(listener);
  return () => {
    textdomainListeners.delete(listener);
  };
}

export function getTextdomainVersion(): number {
  return textdomainVersion;
}

function cacheKey(domain: string, locale: string): string {
  return `${domain}::${locale}`;
}

export function resolveTextdomainUrl(domain: string, locale: string): string {
  const encodedLocale = encodeURIComponent(locale);
  if (domain === "core") {
    return `/api/v1/i18n/core/${encodedLocale}`;
  }
  if (domain.startsWith("plugin:")) {
    const id = domain.slice("plugin:".length);
    if (!id) {
      throw new Error(`Invalid plugin textdomain: "${domain}"`);
    }
    return `/api/v1/i18n/plugins/${encodeURIComponent(id)}/${encodedLocale}`;
  }
  if (domain.startsWith("theme:")) {
    const id = domain.slice("theme:".length);
    if (!id) {
      throw new Error(`Invalid theme textdomain: "${domain}"`);
    }
    return `/api/v1/i18n/themes/${encodeURIComponent(id)}/${encodedLocale}`;
  }
  throw new Error(
    `Unsupported textdomain "${domain}". Expected "core", "plugin:<id>", or "theme:<id>".`,
  );
}

export function getCachedTextdomain(
  domain: string,
  locale: string,
): Record<string, string> | undefined {
  return textdomainCache.get(cacheKey(domain, locale))?.messages;
}

export function clearTextdomainCache(): void {
  textdomainCache.clear();
  inFlightLoads.clear();
  notifyTextdomainListeners();
}

export async function loadTextdomain(
  domain: string,
  locale: string,
  options: LoadTextdomainOptions = {},
): Promise<Record<string, string>> {
  const key = cacheKey(domain, locale);
  const cached = textdomainCache.get(key);
  if (cached && !options.revalidate) {
    return cached.messages;
  }

  const inflight = inFlightLoads.get(key);
  if (inflight) {
    return inflight;
  }

  const url = resolveTextdomainUrl(domain, locale);
  const fetcher = options.fetcher ?? globalThis.fetch;

  const task = (async () => {
    try {
      const headers: Record<string, string> = {
        Accept: "application/json",
      };
      if (cached?.etag) {
        headers["If-None-Match"] = cached.etag;
      }

      const response = await fetcher(url, {
        method: "GET",
        headers,
        cache: "no-cache",
      });

      if (response.status === 304 && cached) {
        return cached.messages;
      }

      if (!response.ok) {
        return cached?.messages ?? {};
      }

      const raw = (await response.json()) as Record<string, string>;
      const adapted = adaptCatalogue(raw ?? {});
      const etag = response.headers?.get("ETag") ?? undefined;

      textdomainCache.set(key, { messages: adapted, etag });

      if (i18n.isInitialized) {
        i18n.addResourceBundle(locale, domain, adapted, true, true);
      }

      notifyTextdomainListeners();
      return adapted;
    } catch {
      return cached?.messages ?? {};
    } finally {
      inFlightLoads.delete(key);
    }
  })();

  inFlightLoads.set(key, task);
  return task;
}

function interpolate(
  template: string,
  params?: Record<string, unknown>,
): string {
  if (!params) return template;
  return template.replace(
    /\{\{?\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}?\}/g,
    (match, name: string) => {
      if (Object.prototype.hasOwnProperty.call(params, name)) {
        const value = params[name];
        return value === undefined || value === null ? "" : String(value);
      }
      return match;
    },
  );
}

export interface UseExtensionTranslationResult {
  t: (
    key: string,
    paramsOrDefault?: Record<string, unknown> | string,
    maybeParams?: Record<string, unknown>,
  ) => string;
  locale: string;
  ready: boolean;
  textdomain: string;
}

export function useExtensionTranslation(
  textdomain: Textdomain | string,
  localeOverride?: string,
): UseExtensionTranslationResult {
  const hookRegistry = useHookRegistry();
  useSyncExternalStore(
    subscribeTextdomains,
    getTextdomainVersion,
    getTextdomainVersion,
  );

  const locale = localeOverride || i18n.language || "zh-CN";
  const cached = getCachedTextdomain(textdomain, locale);

  useEffect(() => {
    if (!cached) {
      void loadTextdomain(textdomain, locale);
    }
  }, [textdomain, locale, cached]);

  const t = useCallback(
    (
      key: string,
      paramsOrDefault?: Record<string, unknown> | string,
      maybeParams?: Record<string, unknown>,
    ): string => {
      const defaultValue =
        typeof paramsOrDefault === "string" ? paramsOrDefault : key;
      const params =
        typeof paramsOrDefault === "object" && paramsOrDefault !== null
          ? paramsOrDefault
          : maybeParams;

      const bundle =
        getCachedTextdomain(textdomain, locale) ??
        (i18n.isInitialized
          ? (i18n.getResourceBundle(locale, textdomain) as
              Record<string, string> | undefined)
          : undefined);

      const raw =
        bundle && Object.prototype.hasOwnProperty.call(bundle, key)
          ? bundle[key]
          : defaultValue;

      const interpolated = interpolate(raw, params);

      return hookRegistry.applyFiltersChecked<string>(
        "i18n.translate",
        interpolated,
        (v): v is string => typeof v === "string",
        key,
        params,
        textdomain,
        locale,
      );
    },
    [hookRegistry, textdomain, locale],
  );

  return {
    t,
    locale,
    ready: cached !== undefined,
    textdomain,
  };
}
