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
import {
  createExtensionApiClient,
  guardExtensionApiClient,
  type ExtensionApiClient,
} from "./extension-api";
import {
  checkExtensionHookRegistration,
  type ExtensionLease,
} from "./extension-leases";

export type { ExtensionApiClient } from "./extension-api";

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
  /**
   * Lease granted by the loader. When present, every registration and API call
   * made through the context stops working once the lease is revoked (timeout,
   * failure or unload), which neutralises modules that finish executing late.
   */
  lease?: ExtensionLease;
}

/**
 * Wraps a router so extensions can only navigate to same-origin absolute
 * paths (never to external URLs or `javascript:` targets), and stop being able
 * to navigate once their lease is revoked.
 */
function guardExtensionRouter(
  router: ExtensionRouter,
  lease?: ExtensionLease,
): ExtensionRouter {
  return {
    navigate(to: string) {
      if (lease && !lease.isActive()) return;
      if (
        typeof to !== "string" ||
        !to.startsWith("/") ||
        to.startsWith("//")
      ) {
        console.warn(
          `[sdk/extension] Blocked extension navigation to "${String(to)}"`,
        );
        return;
      }
      router.navigate(to);
    },
    getCurrentPath: () => router.getCurrentPath(),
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

const NOOP = (): void => {};

function createScopedHooks(
  registry: HookRegistry,
  namespace: string,
  lease?: ExtensionLease,
): ScopedHooks {
  // `lease === undefined` means an unbound context (unit tests / host code):
  // namespace format and template rules still apply, the loaded-set check does not.
  const leaseBinding = lease ?? null;
  const allowed = (kind: "filter" | "action", hookName: string): boolean =>
    checkExtensionHookRegistration(kind, hookName, namespace, leaseBinding);
  return {
    addFilter: (hookName, cb, priority) =>
      allowed("filter", hookName)
        ? registry.addFilter(hookName, namespace, cb, priority)
        : NOOP,
    addFilterAsync: (hookName, cb, priority) =>
      allowed("filter", hookName)
        ? registry.addFilterAsync(hookName, namespace, cb, priority)
        : NOOP,
    removeFilter: (hookName) => registry.removeFilter(hookName, namespace),
    applyFilters: (hookName, initialValue, ...args) =>
      registry.applyFilters(hookName, initialValue, ...args),
    applyFiltersAsync: (hookName, initialValue, ...args) =>
      registry.applyFiltersAsync(hookName, initialValue, ...args),
    addAction: (hookName, cb, priority) =>
      allowed("action", hookName)
        ? registry.addAction(hookName, namespace, cb, priority)
        : NOOP,
    addActionAsync: (hookName, cb, priority) =>
      allowed("action", hookName)
        ? registry.addActionAsync(hookName, namespace, cb, priority)
        : NOOP,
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
  lease?: ExtensionLease,
): ScopedRegions {
  return {
    register: (regionName, item) => {
      if (lease && !lease.isActive()) {
        return NOOP;
      }
      return registry.registerRegionItem(regionName, {
        ...item,
        namespace,
      } as unknown as RegionItem<Record<string, unknown>>);
    },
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
  const { lease } = options;

  return {
    pluginId,
    namespace,
    hooks: createScopedHooks(hookRegistry, namespace, lease),
    regions: createScopedRegions(regionRegistry, namespace, lease),
    i18n: createScopedI18n(hookRegistry, namespace, options.locale),
    api: guardExtensionApiClient(
      options.api ?? createExtensionApiClient(),
      lease,
      namespace,
    ),
    router: guardExtensionRouter(
      options.router ?? createDefaultRouter(),
      lease,
    ),
  };
}

export function createThemeContext(
  themeId: string,
  options: CreateExtensionContextOptions = {},
): UrMailThemeContext {
  const namespace: `theme:${string}` = `theme:${themeId}`;
  const hookRegistry = options.hooks ?? defaultHookRegistry;
  const regionRegistry = options.regions ?? defaultRegionRegistry;
  const { lease } = options;

  return {
    themeId,
    namespace,
    hooks: createScopedHooks(hookRegistry, namespace, lease),
    regions: createScopedRegions(regionRegistry, namespace, lease),
    i18n: createScopedI18n(hookRegistry, namespace, options.locale),
    api: guardExtensionApiClient(
      options.api ?? createExtensionApiClient(),
      lease,
      namespace,
    ),
    router: guardExtensionRouter(
      options.router ?? createDefaultRouter(),
      lease,
    ),
    registerTemplate(name, component) {
      if (lease && !lease.isActive()) return;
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
