import * as React from "react";
import * as ReactDOM from "react-dom";
import * as ReactJSXRuntime from "react/jsx-runtime";
import {
  createPublicHooksApi,
  defaultHookRegistry,
  type PublicHooksApi,
} from "@urmail/hooks";
import * as urmailI18n from "@urmail/i18n";
import * as urmailUI from "@urmail/ui";
import * as urmailSdkApps from "./apps";
import { defaultRegionRegistry } from "./regions";
import {
  getActiveTheme,
  resolveTemplate,
  setActiveTheme,
  subscribeActiveTheme,
} from "./templates";
import { isWorkspaceRoute } from "./workspace-route";
import { revokeExtensionLease } from "./extension-leases";

/**
 * The frozen module table exposed to extension ESM as
 * `window.__URMAIL_RUNTIME__`. Extensions only ever see the narrowed public
 * surfaces below; management primitives (`defaultHookRegistry`,
 * `removeAllByNamespace`, `unloadExtension`, `setActiveTheme`, loaders, ...)
 * stay inside the host bundle.
 */
export interface UrmailRuntime {
  react: typeof React;
  "react-dom": typeof ReactDOM;
  "react/jsx-runtime": typeof ReactJSXRuntime;
  "@urmail/hooks": Readonly<PublicHooksApi>;
  "@urmail/i18n": typeof urmailI18n;
  "@urmail/ui": typeof urmailUI;
  "@urmail/sdk": Readonly<Record<string, unknown>>;
  "@urmail/sdk/apps": typeof urmailSdkApps;
}

declare global {
  interface Window {
    __URMAIL_RUNTIME__?: UrmailRuntime;
  }
}

const activeDeactivators = new Map<string, () => void>();

export function registerExtensionDeactivator(
  namespace: string,
  deactivate: () => void,
): void {
  activeDeactivators.set(namespace, deactivate);
}

/**
 * Removes everything an extension namespace registered (deactivator, hooks,
 * regions, stylesheets, active theme) WITHOUT revoking its lease. Used by the
 * loader right before activation and during error cleanup.
 */
export function clearExtensionRegistrations(namespace: string): void {
  const deactivate = activeDeactivators.get(namespace);
  if (deactivate) {
    activeDeactivators.delete(namespace);
    try {
      deactivate();
    } catch (err) {
      console.warn(
        `[sdk/runtime] deactivate() failed for "${namespace}":`,
        err,
      );
    }
  }

  defaultHookRegistry.removeAllByNamespace(namespace);
  defaultRegionRegistry.removeItemsByNamespace(namespace);

  if (typeof document !== "undefined") {
    document.querySelectorAll('link[data-urmail-ext-css="1"]').forEach((el) => {
      if (el.getAttribute("data-urmail-ext-ns") === namespace) {
        el.remove();
      }
    });
  }

  const activeTheme = getActiveTheme();
  if (activeTheme && `theme:${activeTheme.id}` === namespace) {
    setActiveTheme(null);
  }
}

/**
 * Fully unloads an extension namespace: clears its registrations and revokes
 * its lease so any later registration attempt (for example from a module whose
 * import completed after a timeout) is ignored.
 */
export function unloadExtension(namespace: string): void {
  revokeExtensionLease(namespace);
  clearExtensionRegistrations(namespace);
}

let runtimeSingleton: UrmailRuntime | undefined;

function installRuntimeOnWindow(runtime: UrmailRuntime): void {
  if (typeof window === "undefined") return;
  try {
    Object.defineProperty(window, "__URMAIL_RUNTIME__", {
      value: runtime,
      writable: false,
      configurable: false,
      enumerable: false,
    });
  } catch (err) {
    // A previous definition is non-configurable (or the property was seized
    // before the host booted). Keep going: `getUrmailRuntime` still returns
    // the host's own singleton.
    console.warn("[sdk/runtime] could not install __URMAIL_RUNTIME__:", err);
  }
}

/**
 * Builds (once) and installs the extension runtime. Subsequent calls return
 * the existing frozen runtime; `sdkExports` is only honoured by the first call.
 */
export function initRuntimeBridge(
  sdkExports: Record<string, unknown> = {},
): UrmailRuntime {
  if (runtimeSingleton) {
    return runtimeSingleton;
  }

  const sdkPublic = Object.freeze({
    ...urmailSdkApps,
    resolveTemplate,
    getActiveTheme,
    subscribeActiveTheme,
    isWorkspaceRoute,
    getUrmailRuntime,
    ...sdkExports,
  });

  // Read-only on purpose: registrations must go through the lease-bound
  // `ctx.hooks`, never through a shared facade that takes a namespace string.
  const hooksPublic = createPublicHooksApi(defaultHookRegistry);

  const runtime: UrmailRuntime = Object.freeze({
    react: React,
    "react-dom": ReactDOM,
    "react/jsx-runtime": ReactJSXRuntime,
    "@urmail/hooks": hooksPublic,
    "@urmail/i18n": urmailI18n,
    "@urmail/ui": urmailUI,
    "@urmail/sdk": sdkPublic,
    "@urmail/sdk/apps": urmailSdkApps,
  });

  runtimeSingleton = runtime;
  installRuntimeOnWindow(runtime);
  return runtime;
}

export function getUrmailRuntime(): UrmailRuntime | undefined {
  if (typeof window === "undefined") {
    return undefined;
  }
  return window.__URMAIL_RUNTIME__ ?? runtimeSingleton;
}
