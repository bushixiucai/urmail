import * as React from "react";
import * as ReactDOM from "react-dom";
import * as ReactJSXRuntime from "react/jsx-runtime";
import * as urmailHooks from "@urmail/hooks";
import * as urmailI18n from "@urmail/i18n";
import * as urmailUI from "@urmail/ui";
import * as urmailSdkApps from "./apps";
import { createPluginContext, createThemeContext } from "./context";
import {
  defaultRegionRegistry,
  RegionRegistry,
  registerRegionItem,
} from "./regions";
import {
  getActiveTheme,
  resolveTemplate,
  setActiveTheme,
  subscribeActiveTheme,
} from "./templates";
import { isWorkspaceRoute, loadWorkspaceExtensions } from "./esm-loader";

export interface UrmailRuntime {
  react: typeof React;
  "react-dom": typeof ReactDOM;
  "react/jsx-runtime": typeof ReactJSXRuntime;
  "@urmail/hooks": typeof urmailHooks;
  "@urmail/i18n": typeof urmailI18n;
  "@urmail/ui": typeof urmailUI;
  "@urmail/sdk": Record<string, unknown>;
  "@urmail/sdk/apps": typeof urmailSdkApps;
  unloadExtension: (namespace: string) => void;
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

export function unloadExtension(namespace: string): void {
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

  urmailHooks.defaultHookRegistry.removeAllByNamespace(namespace);
  defaultRegionRegistry.removeItemsByNamespace(namespace);

  const activeTheme = getActiveTheme();
  if (activeTheme && `theme:${activeTheme.id}` === namespace) {
    setActiveTheme(null);
  }
}

export function initRuntimeBridge(
  sdkExports: Record<string, unknown> = {},
): UrmailRuntime {
  const runtime: UrmailRuntime = {
    react: React,
    "react-dom": ReactDOM,
    "react/jsx-runtime": ReactJSXRuntime,
    "@urmail/hooks": urmailHooks,
    "@urmail/i18n": urmailI18n,
    "@urmail/ui": urmailUI,
    "@urmail/sdk": {
      ...urmailSdkApps,
      createPluginContext,
      createThemeContext,
      RegionRegistry,
      defaultRegionRegistry,
      registerRegionItem,
      resolveTemplate,
      setActiveTheme,
      getActiveTheme,
      subscribeActiveTheme,
      isWorkspaceRoute,
      loadWorkspaceExtensions,
      getUrmailRuntime,
      initRuntimeBridge,
      registerExtensionDeactivator,
      unloadExtension,
      ...sdkExports,
    },
    "@urmail/sdk/apps": urmailSdkApps,
    unloadExtension,
  };

  if (typeof window !== "undefined") {
    window.__URMAIL_RUNTIME__ = runtime;
  }

  return runtime;
}

export function getUrmailRuntime(): UrmailRuntime | undefined {
  if (typeof window === "undefined") {
    return undefined;
  }
  return window.__URMAIL_RUNTIME__;
}
