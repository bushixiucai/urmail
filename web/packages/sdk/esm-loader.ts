import type { ComponentType } from "react";
import {
  createPluginContext,
  createThemeContext,
  type CreateExtensionContextOptions,
  type UrMailPluginContext,
  type UrMailThemeContext,
} from "./context";
import {
  initRuntimeBridge,
  registerExtensionDeactivator,
  unloadExtension,
} from "./runtime-bridge";

export interface WorkspaceExtensionDescriptor {
  id: string;
  kind: "plugin" | "theme";
  entryUrl: string;
  stylesheets?: string[];
}

export type ExtensionActivateFn = (
  ctx: UrMailPluginContext | UrMailThemeContext,
) => void | (() => void) | Promise<void | (() => void)>;

export interface LoadedExtensionDefaultObject {
  activate?: ExtensionActivateFn;
  register?: ExtensionActivateFn;
  setup?: ExtensionActivateFn;
  deactivate?: () => void;
  templates?: Record<string, ComponentType<Record<string, unknown>>>;
}

export interface LoadedExtensionModule {
  activate?: ExtensionActivateFn;
  register?: ExtensionActivateFn;
  setup?: ExtensionActivateFn;
  deactivate?: () => void;
  templates?: Record<string, ComponentType<Record<string, unknown>>>;
  default?: ExtensionActivateFn | LoadedExtensionDefaultObject;
}

export interface LoadWorkspaceExtensionsOptions {
  pathname?: string;
  extensions?: WorkspaceExtensionDescriptor[];
  manifestUrl?: string;
  headers?: Record<string, string>;
  fetcher?: typeof fetch;
  importer?: (url: string) => Promise<LoadedExtensionModule>;
  contextOptions?: CreateExtensionContextOptions;
}

export interface LoadWorkspaceExtensionsResult {
  skipped: boolean;
  reason?: string;
  loaded: string[];
  failed: Array<{ id: string; error: unknown }>;
}

export function isWorkspaceRoute(pathname?: string): boolean {
  const path =
    pathname ??
    (typeof window !== "undefined" ? window.location.pathname : "/");
  return path === "/workspace" || path.startsWith("/workspace/");
}

const DEFAULT_EXTENSION_LOAD_TIMEOUT_MS = 5000;

function withTimeout<T>(
  promise: Promise<T>,
  timeoutMs: number,
  label: string,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error(`Extension load timeout (${timeoutMs}ms): ${label}`));
    }, timeoutMs);
    promise.then(
      (val) => {
        clearTimeout(timer);
        resolve(val);
      },
      (err) => {
        clearTimeout(timer);
        reject(err);
      },
    );
  });
}

function injectExtensionStylesheets(
  stylesheets: string[] | undefined,
  namespace: string,
): void {
  if (typeof document === "undefined" || !Array.isArray(stylesheets)) {
    return;
  }
  const existingHrefs = new Set<string>();
  document.querySelectorAll('link[rel="stylesheet"]').forEach((el) => {
    const rawAttr = el.getAttribute("href");
    if (rawAttr) existingHrefs.add(rawAttr);
    if (el instanceof HTMLLinkElement && el.href) {
      existingHrefs.add(el.href);
    }
  });
  for (const rawHref of stylesheets) {
    if (typeof rawHref !== "string") continue;
    const href = rawHref.trim();
    if (!href || existingHrefs.has(href)) continue;
    existingHrefs.add(href);
    const link = document.createElement("link");
    link.rel = "stylesheet";
    link.href = href;
    link.setAttribute("data-urmail-ext-css", "1");
    link.setAttribute("data-urmail-ext-ns", namespace);
    document.head.appendChild(link);
  }
}

const loadedWorkspaceNamespaces = new Set<string>();

export function unloadAllWorkspaceExtensions(): void {
  activeLoadSeq += 1;
  for (const ns of Array.from(loadedWorkspaceNamespaces)) {
    unloadExtension(ns);
    loadedWorkspaceNamespaces.delete(ns);
  }
  if (typeof document !== "undefined") {
    document
      .querySelectorAll('link[data-urmail-ext-css="1"]')
      .forEach((el) => el.remove());
  }
}

let activeLoadSeq = 0;

export async function loadWorkspaceExtensions(
  options: LoadWorkspaceExtensionsOptions = {},
): Promise<LoadWorkspaceExtensionsResult> {
  if (!isWorkspaceRoute(options.pathname)) {
    return {
      skipped: true,
      reason: "non-workspace-route",
      loaded: [],
      failed: [],
    };
  }

  const mySeq = ++activeLoadSeq;
  initRuntimeBridge();

  let descriptors = options.extensions;
  if (!descriptors) {
    const fetcher = options.fetcher ?? globalThis.fetch;
    const manifestUrl = options.manifestUrl ?? "/api/v1/workspace/extensions";
    try {
      const res = await fetcher(manifestUrl, {
        method: "GET",
        credentials: "same-origin",
        headers: {
          Accept: "application/json",
          ...(options.headers ?? {}),
        },
      });
      if (mySeq !== activeLoadSeq) {
        return { skipped: true, reason: "superseded", loaded: [], failed: [] };
      }
      if (!res.ok) {
        return {
          skipped: false,
          loaded: [],
          failed: [
            {
              id: "__manifest__",
              error: new Error(`Failed to fetch manifest (${res.status})`),
            },
          ],
        };
      }
      const data = (await res.json()) as
        | WorkspaceExtensionDescriptor[]
        | { extensions?: WorkspaceExtensionDescriptor[] };
      if (mySeq !== activeLoadSeq) {
        return { skipped: true, reason: "superseded", loaded: [], failed: [] };
      }
      descriptors = Array.isArray(data) ? data : (data.extensions ?? []);
    } catch (error) {
      return {
        skipped: false,
        loaded: [],
        failed: [{ id: "__manifest__", error }],
      };
    }
  }

  const importer =
    options.importer ??
    ((url: string) =>
      import(/* @vite-ignore */ url) as Promise<LoadedExtensionModule>);

  const loaded: string[] = [];
  const failed: Array<{ id: string; error: unknown }> = [];

  const loadOne = async (ext: WorkspaceExtensionDescriptor): Promise<void> => {
    if (mySeq !== activeLoadSeq) {
      return;
    }
    const namespace =
      ext.kind === "theme" ? `theme:${ext.id}` : `plugin:${ext.id}`;
    try {
      injectExtensionStylesheets(ext.stylesheets, namespace);
      const mod = await withTimeout(
        importer(ext.entryUrl),
        DEFAULT_EXTENSION_LOAD_TIMEOUT_MS,
        `${namespace}:import`,
      );
      if (mySeq !== activeLoadSeq) {
        unloadExtension(namespace);
        return;
      }
      // Unload synchronously right before activate() so concurrent reloads
      // cannot both pass unloadExtension() before registering hooks/regions.
      unloadExtension(namespace);
      injectExtensionStylesheets(ext.stylesheets, namespace);
      const ctx =
        ext.kind === "theme"
          ? createThemeContext(ext.id, options.contextOptions)
          : createPluginContext(ext.id, options.contextOptions);

      const defaultObj =
        mod.default && typeof mod.default === "object"
          ? mod.default
          : undefined;
      const activateFn =
        mod.activate ??
        defaultObj?.activate ??
        defaultObj?.register ??
        defaultObj?.setup ??
        mod.register ??
        mod.setup ??
        (typeof mod.default === "function" ? mod.default : undefined);
      let cleanup: void | (() => void) = undefined;
      if (typeof activateFn === "function") {
        cleanup = await withTimeout(
          Promise.resolve(activateFn(ctx)),
          DEFAULT_EXTENSION_LOAD_TIMEOUT_MS,
          `${namespace}:activate`,
        );
      }
      if (mySeq !== activeLoadSeq) {
        if (typeof cleanup === "function") {
          try {
            cleanup();
          } catch {
            // ignore
          }
        }
        unloadExtension(namespace);
        return;
      }

      if (ext.kind === "theme") {
        const themeCtx = ctx as UrMailThemeContext;
        const templates = mod.templates ?? defaultObj?.templates;
        if (templates && typeof templates === "object") {
          for (const [name, comp] of Object.entries(templates)) {
            if (typeof comp === "function") {
              themeCtx.registerTemplate(name, comp);
            }
          }
        }
      }

      const deactivateFn = mod.deactivate ?? defaultObj?.deactivate;
      if (typeof cleanup === "function") {
        registerExtensionDeactivator(namespace, cleanup);
      } else if (typeof deactivateFn === "function") {
        registerExtensionDeactivator(namespace, deactivateFn);
      }

      loadedWorkspaceNamespaces.add(namespace);
      loaded.push(namespace);
    } catch (error) {
      unloadExtension(namespace);
      loadedWorkspaceNamespaces.delete(namespace);
      console.warn(
        `[sdk/esm-loader] Failed to load extension "${namespace}" from "${ext.entryUrl}":`,
        error,
      );
      failed.push({ id: namespace, error });
    }
  };

  const plugins = descriptors.filter((d) => d.kind !== "theme");
  const themes = descriptors.filter((d) => d.kind === "theme");

  await Promise.allSettled(plugins.map((ext) => loadOne(ext)));
  if (mySeq !== activeLoadSeq) {
    return { skipped: true, reason: "superseded", loaded, failed };
  }
  await Promise.allSettled(themes.map((ext) => loadOne(ext)));
  if (mySeq !== activeLoadSeq) {
    return { skipped: true, reason: "superseded", loaded, failed };
  }

  return {
    skipped: false,
    loaded,
    failed,
  };
}
