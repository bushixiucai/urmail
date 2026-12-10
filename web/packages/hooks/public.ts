import { useSyncExternalStore } from "react";
import type { HookRegistry } from "./registry";

/**
 * The read-only `@urmail/hooks` surface exposed to extension ESM through
 * `window.__URMAIL_RUNTIME__`.
 *
 * It deliberately has NO registration capability (`add*`) and no management
 * operations (`removeAllByNamespace`, `removeFilter`/`removeAction`,
 * `defaultHookRegistry`, `HookRegistry`, registry providers). Registrations
 * are only possible through the `ctx.hooks` object handed to `activate()`,
 * which is bound to the extension's own namespace lease. A shared, unbound
 * facade could otherwise borrow another loaded extension's namespace (for
 * example `theme:<id>` to register `theme.template:*` overrides).
 */
export interface PublicHooksApi {
  applyFilters<T>(hookName: string, initialValue: T, ...args: unknown[]): T;
  applyFiltersAsync<T>(
    hookName: string,
    initialValue: T,
    ...args: unknown[]
  ): Promise<T>;
  doAction(hookName: string, ...args: unknown[]): void;
  doActionAsync(hookName: string, ...args: unknown[]): Promise<void>;
  hasFilter(hookName: string): boolean;
  hasAction(hookName: string): boolean;
  /** Recomputes the filtered value whenever registrations change. */
  useFilteredValue<T>(hookName: string, initialValue: T, ...args: unknown[]): T;
}

export function createPublicHooksApi(
  registry: HookRegistry,
): Readonly<PublicHooksApi> {
  const api: PublicHooksApi = {
    applyFilters: (hookName, initialValue, ...args) =>
      registry.applyFilters(hookName, initialValue, ...args),
    applyFiltersAsync: (hookName, initialValue, ...args) =>
      registry.applyFiltersAsync(hookName, initialValue, ...args),
    doAction: (hookName, ...args) => registry.doAction(hookName, ...args),
    doActionAsync: (hookName, ...args) =>
      registry.doActionAsync(hookName, ...args),
    hasFilter: (hookName) => registry.hasFilter(hookName),
    hasAction: (hookName) => registry.hasAction(hookName),
    useFilteredValue: <T>(
      hookName: string,
      initialValue: T,
      ...args: unknown[]
    ): T => {
      useSyncExternalStore(
        registry.subscribe,
        registry.getVersion,
        registry.getVersion,
      );
      return registry.applyFilters<T>(hookName, initialValue, ...args);
    },
  };
  return Object.freeze(api);
}
