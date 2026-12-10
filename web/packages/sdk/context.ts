import type { ComponentType } from "react";
import {
  defaultHookRegistry,
  type ActionCallback,
  type AsyncActionCallback,
  type AsyncFilterCallback,
  type FilterCallback,
  type HookRegistry,
} from "@urmail/hooks";
import {
  getCachedTextdomain,
  loadTextdomain,
  type Textdomain,
} from "@urmail/i18n";
import {
  defaultRegionRegistry,
  type RegionItem,
  type RegionRegistry,
} from "./regions";
import { getActiveTheme, setActiveTheme } from "./templates";

export interface ExtensionApiClient {
  request<T = unknown>(path: string, init?: RequestInit): Promise<T>;
  get<T = unknown>(path: string): Promise<T>;
  post<T = unknown>(path: string, body?: unknown): Promise<T>;
}

export interface ExtensionRouter {
  navigate(to: string): void;
  getCurrentPath(): string;
}

export interface ExtensionI18n {
  textdomain: Textdomain | string;
  load(locale: string): Promise<Record<string, string>>;
  t(
    key: string,
    paramsOrDefault?: Record<string, unknown> | string,
    maybeParams?: Record<string, unknown>,
  ): string;
}

export interface ScopedHooks {
  addFilter<T = unknown>(
    hookName: string,
    callback: FilterCallback<T>,
    priority?: number,
  ): () => void;
  addFilterAsync<T = unknown>(
    hookName: string,
    callback: AsyncFilterCallback<T>,
    priority?: number,
  ): () => void;
  removeFilter(hookName: string): number;
  applyFilters<T>(hookName: string, initialValue: T, ...args: unknown[]): T;
  applyFiltersAsync<T>(
    hookName: string,
    initialValue: T,
    ...args: unknown[]
  ): Promise<T>;
  addAction(
    hookName: string,
    callback: ActionCallback,
    priority?: number,
  ): () => void;
  addActionAsync(
    hookName: string,
    callback: AsyncActionCallback,
    priority?: number,
  ): () => void;
  removeAction(hookName: string): number;
  doAction(hookName: string, ...args: unknown[]): void;
  doActionAsync(hookName: string, ...args: unknown[]): Promise<void>;
  removeAll(): number;
}

export interface ScopedRegions {
  register<TContext = Record<string, unknown>>(
    regionName: string,
    item: Omit<RegionItem<TContext>, "namespace"> & { namespace?: string },
  ): () => void;
  removeAll(): number;
}

export interface UrMailPluginContext {
  pluginId: string;
  namespace: `plugin:${string}`;
  hooks: ScopedHooks;
  regions: ScopedRegions;
  i18n: ExtensionI18n;
  api: ExtensionApiClient;
  router: ExtensionRouter;
}

export interface UrMailThemeContext {
  themeId: string;
  namespace: `theme:${string}`;
  hooks: ScopedHooks;
  regions: ScopedRegions;
  i18n: ExtensionI18n;
  api: ExtensionApiClient;
  router: ExtensionRouter;
  registerTemplate<P extends object = Record<string, unknown>>(
    name: string,
    component: ComponentType<P>,
  ): void;
}

export interface CreateExtensionContextOptions {
  hooks?: HookRegistry;
  regions?: RegionRegistry;
  api?: ExtensionApiClient;
  router?: ExtensionRouter;
  locale?: string;
}

function readCookieValue(name: string): string | null {
  if (typeof document === "undefined" || !document.cookie) {
    return null;
  }
  const pairs = document.cookie.split(";");
  for (const pair of pairs) {
    const idx = pair.indexOf("=");
    if (idx === -1) continue;
    const key = pair.slice(0, idx).trim();
    if (key === name) {
      return decodeURIComponent(pair.slice(idx + 1).trim());
    }
  }
  return null;
}

function assertSameOriginApiPath(path: string): string {
  const trimmed = String(path ?? "").trim();
  if (!trimmed || trimmed.startsWith("//") || trimmed.includes("\\")) {
    throw new Error(`Disallowed extension API URL: ${path}`);
  }
  const resolved = new URL(trimmed, window.location.origin);
  if (
    resolved.origin !== window.location.origin ||
    !resolved.pathname.startsWith("/api/")
  ) {
    throw new Error(`Disallowed extension API URL: ${path}`);
  }
  return `${resolved.pathname}${resolved.search}`;
}

function createDefaultApiClient(): ExtensionApiClient {
  const request = async <T = unknown>(
    path: string,
    init?: RequestInit,
  ): Promise<T> => {
    const safePath = assertSameOriginApiPath(path);
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = new Headers(init?.headers);
    if (
      method !== "GET" &&
      method !== "HEAD" &&
      method !== "OPTIONS" &&
      !headers.has("X-CSRF-Token")
    ) {
      const csrf =
        readCookieValue("__Host-urmail_csrf") ?? readCookieValue("urmail_csrf");
      if (csrf) {
        headers.set("X-CSRF-Token", csrf);
      }
    }
    const response = await globalThis.fetch(safePath, {
      credentials: "same-origin",
      ...init,
      headers,
    });
    if (!response.ok) {
      throw new Error(`Request failed (${response.status}): ${safePath}`);
    }
    return (await response.json()) as T;
  };

  return {
    request,
    get: <T = unknown>(path: string) => request<T>(path, { method: "GET" }),
    post: <T = unknown>(path: string, body?: unknown) =>
      request<T>(path, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
      }),
  };
}

function createDefaultRouter(): ExtensionRouter {
  return {
    navigate(to: string) {
      if (typeof window !== "undefined") {
        window.history.pushState(null, "", to);
        window.dispatchEvent(new PopStateEvent("popstate"));
      }
    },
    getCurrentPath() {
      if (typeof window !== "undefined") {
        return window.location.pathname;
      }
      return "/";
    },
  };
}

function createScopedHooks(
  registry: HookRegistry,
  namespace: string,
): ScopedHooks {
  return {
    addFilter: (hookName, cb, priority) =>
      registry.addFilter(hookName, namespace, cb, priority),
    addFilterAsync: (hookName, cb, priority) =>
      registry.addFilterAsync(hookName, namespace, cb, priority),
    removeFilter: (hookName) => registry.removeFilter(hookName, namespace),
    applyFilters: (hookName, initialValue, ...args) =>
      registry.applyFilters(hookName, initialValue, ...args),
    applyFiltersAsync: (hookName, initialValue, ...args) =>
      registry.applyFiltersAsync(hookName, initialValue, ...args),
    addAction: (hookName, cb, priority) =>
      registry.addAction(hookName, namespace, cb, priority),
    addActionAsync: (hookName, cb, priority) =>
      registry.addActionAsync(hookName, namespace, cb, priority),
    removeAction: (hookName) => registry.removeAction(hookName, namespace),
    doAction: (hookName, ...args) => registry.doAction(hookName, ...args),
    doActionAsync: (hookName, ...args) =>
      registry.doActionAsync(hookName, ...args),
    removeAll: () => registry.removeAllByNamespace(namespace),
  };
}

function createScopedRegions(
  registry: RegionRegistry,
  namespace: string,
): ScopedRegions {
  return {
    register: (regionName, item) =>
      registry.registerRegionItem(regionName, {
        ...item,
        namespace,
      } as unknown as RegionItem<Record<string, unknown>>),
    removeAll: () => registry.removeItemsByNamespace(namespace),
  };
}

function createScopedI18n(
  hooks: HookRegistry,
  textdomain: Textdomain | string,
  defaultLocale = "zh-CN",
): ExtensionI18n {
  return {
    textdomain,
    load: (locale: string) => loadTextdomain(textdomain, locale),
    t(key, paramsOrDefault, maybeParams) {
      const defaultValue =
        typeof paramsOrDefault === "string" ? paramsOrDefault : key;
      const params =
        typeof paramsOrDefault === "object" && paramsOrDefault !== null
          ? paramsOrDefault
          : maybeParams;
      const bundle = getCachedTextdomain(textdomain, defaultLocale);
      const raw =
        bundle && Object.prototype.hasOwnProperty.call(bundle, key)
          ? bundle[key]
          : defaultValue;
      const interpolated = params
        ? raw.replace(
            /\{\{?\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}?\}/g,
            (match, name: string) =>
              Object.prototype.hasOwnProperty.call(params, name)
                ? String(params[name] ?? "")
                : match,
          )
        : raw;
      return hooks.applyFilters<string>(
        "i18n.translate",
        interpolated,
        key,
        params,
        textdomain,
        defaultLocale,
      );
    },
  };
}

export function createPluginContext(
  pluginId: string,
  options: CreateExtensionContextOptions = {},
): UrMailPluginContext {
  const namespace: `plugin:${string}` = `plugin:${pluginId}`;
  const hookRegistry = options.hooks ?? defaultHookRegistry;
  const regionRegistry = options.regions ?? defaultRegionRegistry;

  return {
    pluginId,
    namespace,
    hooks: createScopedHooks(hookRegistry, namespace),
    regions: createScopedRegions(regionRegistry, namespace),
    i18n: createScopedI18n(hookRegistry, namespace, options.locale),
    api: options.api ?? createDefaultApiClient(),
    router: options.router ?? createDefaultRouter(),
  };
}

export function createThemeContext(
  themeId: string,
  options: CreateExtensionContextOptions = {},
): UrMailThemeContext {
  const namespace: `theme:${string}` = `theme:${themeId}`;
  const hookRegistry = options.hooks ?? defaultHookRegistry;
  const regionRegistry = options.regions ?? defaultRegionRegistry;

  return {
    themeId,
    namespace,
    hooks: createScopedHooks(hookRegistry, namespace),
    regions: createScopedRegions(regionRegistry, namespace),
    i18n: createScopedI18n(hookRegistry, namespace, options.locale),
    api: options.api ?? createDefaultApiClient(),
    router: options.router ?? createDefaultRouter(),
    registerTemplate(name, component) {
      const current = getActiveTheme();
      const typedComponent = component as unknown as ComponentType<
        Record<string, unknown>
      >;
      if (current && current.id === themeId) {
        setActiveTheme({
          ...current,
          templates: {
            ...(current.templates ?? {}),
            [name]: typedComponent,
          },
        });
      } else {
        setActiveTheme({
          id: themeId,
          templates: { [name]: typedComponent },
        });
      }
    },
  };
}
