import type { ComponentType } from "react";
import {
  createPluginContext,
  createThemeContext,
  type CreateExtensionContextOptions,
  type UrMailPluginContext,
  type UrMailThemeContext,
} from "./context";
import {
  acquireExtensionLease,
  getExtensionLease,
  isExtensionNamespace,
  listLeasedNamespaces,
  revokeAllExtensionLeases,
  type ExtensionLease,
} from "./extension-leases";
import {
  clearExtensionRegistrations,
  initRuntimeBridge,
  registerExtensionDeactivator,
  unloadExtension,
} from "./runtime-bridge";
import {
  checkUIContract,
  IncompatibleUIContractError,
  type UIContractDeclaration,
} from "./ui-contract";
import { isWorkspaceRoute } from "./workspace-route";

export { isWorkspaceRoute };

export interface WorkspaceExtensionDescriptor extends UIContractDeclaration {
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
  /** Timeout for the manifest request (ms). Defaults to 5000. */
  manifestTimeoutMs?: number;
  /** Timeout for each module import (ms). Defaults to 5000. */
  importTimeoutMs?: number;
  /** Timeout for each activate()/register() call (ms). Defaults to 5000. */
  activateTimeoutMs?: number;
}

export interface FailedExtensionLoad {
  id: string;
  error: unknown;
  /** True when the extension was refused because its UI contract is unsupported. */
  incompatible?: boolean;
  /** True when the failure was a load/activate timeout (the watchdog counts these). */
  timedOut?: boolean;
}

export interface LoadWorkspaceExtensionsResult {
  skipped: boolean;
  reason?: string;
  loaded: string[];
  failed: FailedExtensionLoad[];
  /** True when the server reported `safe_mode: true`; nothing was loaded. */
  safeMode?: boolean;
}

export class ExtensionTimeoutError extends Error {
  readonly timeoutMs: number;
  constructor(timeoutMs: number, label: string) {
    super(`Extension load timeout (${timeoutMs}ms): ${label}`);
    this.name = "ExtensionTimeoutError";
    this.timeoutMs = timeoutMs;
  }
}

const DEFAULT_EXTENSION_LOAD_TIMEOUT_MS = 5000;
const EXTENSION_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;

/**
 * Races `promise` against a timer. A timed-out promise cannot be cancelled
 * (dynamic `import()` in particular), so `onLate` is invoked with its eventual
 * result so the caller can discard it; correctness for late modules is ensured
 * by lease revocation, not by this helper.
 */
function withTimeout<T>(
  promise: Promise<T>,
  timeoutMs: number,
  label: string,
  onLate?: (value: T) => void,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    let settled = false;
    const timer = setTimeout(() => {
      settled = true;
      reject(new ExtensionTimeoutError(timeoutMs, label));
    }, timeoutMs);
    promise.then(
      (val) => {
        clearTimeout(timer);
        if (settled) {
          onLate?.(val);
          return;
        }
        settled = true;
        resolve(val);
      },
      (err) => {
        clearTimeout(timer);
        if (settled) return;
        settled = true;
        reject(err);
      },
    );
  });
}

function toSameOriginUrl(raw: string): URL | null {
  if (typeof window === "undefined") return null;
  try {
    const resolved = new URL(raw, window.location.origin);
    if (resolved.origin !== window.location.origin) return null;
    return resolved;
  } catch {
    return null;
  }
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
    // Extension stylesheets are served from our own origin only.
    if (!toSameOriginUrl(href)) {
      console.warn(
        `[sdk/esm-loader] Ignoring cross-origin stylesheet for "${namespace}": ${href}`,
      );
      continue;
    }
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
/**
 * Set as soon as any extension module import is attempted in this document.
 * Unloading removes registrations but cannot undo module-level JS state,
 * timers or listeners, so the document stays "dirty" until a full reload.
 */
let extensionScriptsImported = false;
let activeLoadSeq = 0;
let activeManifestController: AbortController | null = null;

export function getLoadedWorkspaceNamespaces(): string[] {
  return Array.from(loadedWorkspaceNamespaces);
}

/**
 * True when extension code may be live in this document (namespaces are
 * loaded, or a module import has ever been attempted). Used to decide between
 * SPA navigation and a full page load when leaving `/workspace/*`.
 */
export function hasLoadedWorkspaceExtensions(): boolean {
  return loadedWorkspaceNamespaces.size > 0 || extensionScriptsImported;
}

/** Test helper: forget that scripts were imported (a full reload does this). */
export function resetWorkspaceExtensionStateForTests(): void {
  loadedWorkspaceNamespaces.clear();
  extensionScriptsImported = false;
}

export function unloadAllWorkspaceExtensions(): void {
  activeLoadSeq += 1;
  activeManifestController?.abort();
  activeManifestController = null;
  // Revoke first so in-flight modules cannot register while we clean up. The
  // leased set also covers loads that are still in flight (their top-level
  // module code may already have registered hooks).
  const namespaces = new Set([
    ...loadedWorkspaceNamespaces,
    ...listLeasedNamespaces(),
  ]);
  revokeAllExtensionLeases();
  for (const ns of namespaces) {
    unloadExtension(ns);
  }
  loadedWorkspaceNamespaces.clear();
  if (typeof document !== "undefined") {
    document
      .querySelectorAll('link[data-urmail-ext-css="1"]')
      .forEach((el) => el.remove());
  }
}

type ManifestPayload =
  | WorkspaceExtensionDescriptor[]
  | {
      extensions?: WorkspaceExtensionDescriptor[];
      safe_mode?: boolean;
    };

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

  const importTimeoutMs =
    options.importTimeoutMs ?? DEFAULT_EXTENSION_LOAD_TIMEOUT_MS;
  const activateTimeoutMs =
    options.activateTimeoutMs ?? DEFAULT_EXTENSION_LOAD_TIMEOUT_MS;

  let descriptors = options.extensions;
  if (!descriptors) {
    const fetcher = options.fetcher ?? globalThis.fetch;
    const manifestUrl = options.manifestUrl ?? "/api/v1/workspace/extensions";
    const manifestTimeoutMs =
      options.manifestTimeoutMs ?? DEFAULT_EXTENSION_LOAD_TIMEOUT_MS;
    activeManifestController?.abort();
    const controller = new AbortController();
    activeManifestController = controller;
    const timer = setTimeout(() => controller.abort(), manifestTimeoutMs);
    try {
      const res = await fetcher(manifestUrl, {
        method: "GET",
        credentials: "same-origin",
        headers: {
          Accept: "application/json",
          ...(options.headers ?? {}),
        },
        signal: controller.signal,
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
      const data = (await res.json()) as ManifestPayload;
      if (mySeq !== activeLoadSeq) {
        return { skipped: true, reason: "superseded", loaded: [], failed: [] };
      }
      if (!Array.isArray(data) && data?.safe_mode === true) {
        // Server-side safe mode: never load any extension.
        return { skipped: false, loaded: [], failed: [], safeMode: true };
      }
      descriptors = Array.isArray(data) ? data : (data?.extensions ?? []);
    } catch (error) {
      const timedOut = controller.signal.aborted && mySeq === activeLoadSeq;
      return {
        skipped: false,
        loaded: [],
        failed: [
          {
            id: "__manifest__",
            error: timedOut
              ? new ExtensionTimeoutError(manifestTimeoutMs, "manifest")
              : error,
            timedOut,
          },
        ],
      };
    } finally {
      clearTimeout(timer);
      if (activeManifestController === controller) {
        activeManifestController = null;
      }
    }
  }

  const importer =
    options.importer ??
    ((url: string) =>
      import(/* @vite-ignore */ url) as Promise<LoadedExtensionModule>);

  const loaded: string[] = [];
  const failed: FailedExtensionLoad[] = [];

  // Tears down one load attempt. A stale attempt whose namespace has since
  // been re-leased by a newer run must not touch that newer run's state.
  const teardown = (namespace: string, lease?: ExtensionLease): void => {
    const current = getExtensionLease(namespace);
    if (lease && current && current !== lease) {
      return;
    }
    lease?.revoke();
    loadedWorkspaceNamespaces.delete(namespace);
    unloadExtension(namespace);
  };

  const loadOne = async (ext: WorkspaceExtensionDescriptor): Promise<void> => {
    if (mySeq !== activeLoadSeq) {
      return;
    }
    const namespace =
      ext.kind === "theme" ? `theme:${ext.id}` : `plugin:${ext.id}`;
    if (
      !EXTENSION_ID_RE.test(String(ext.id ?? "")) ||
      !isExtensionNamespace(namespace)
    ) {
      failed.push({
        id: namespace,
        error: new Error(`Invalid extension id: ${String(ext.id)}`),
      });
      return;
    }
    // Refuse extensions written against a newer UI contract than this core
    // provides: their selectors/variables cannot be honoured, so they must not
    // run at all (themes then fall back to the built-in one).
    const contract = checkUIContract(ext);
    if (!contract.compatible) {
      const error = new IncompatibleUIContractError(namespace, contract);
      console.warn(`[sdk/esm-loader] Skipping extension: ${error.message}`);
      failed.push({ id: namespace, error, incompatible: true });
      return;
    }
    const entry = toSameOriginUrl(String(ext.entryUrl ?? ""));
    if (!entry) {
      failed.push({
        id: namespace,
        error: new Error(`Disallowed extension entry URL: ${ext.entryUrl}`),
      });
      return;
    }

    // The lease is the generation token for this load: once revoked (timeout,
    // failure, unload, supersession) late module code can register nothing.
    const lease: ExtensionLease = acquireExtensionLease(namespace, mySeq);
    try {
      injectExtensionStylesheets(ext.stylesheets, namespace);
      extensionScriptsImported = true;
      const mod = await withTimeout(
        importer(entry.href),
        importTimeoutMs,
        `${namespace}:import`,
      );
      if (!lease.isActive() || mySeq !== activeLoadSeq) {
        teardown(namespace, lease);
        return;
      }
      // Clear synchronously right before activate() so concurrent reloads
      // cannot both register hooks/regions for the same namespace.
      clearExtensionRegistrations(namespace);
      injectExtensionStylesheets(ext.stylesheets, namespace);
      const ctxOptions: CreateExtensionContextOptions = {
        ...options.contextOptions,
        lease,
      };
      const ctx =
        ext.kind === "theme"
          ? createThemeContext(ext.id, ctxOptions)
          : createPluginContext(ext.id, ctxOptions);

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
          activateTimeoutMs,
          `${namespace}:activate`,
          (lateCleanup) => {
            // activate() finished after we gave up on it: undo its work.
            if (typeof lateCleanup === "function") {
              try {
                lateCleanup();
              } catch {
                // ignore
              }
            }
          },
        );
      }
      if (!lease.isActive() || mySeq !== activeLoadSeq) {
        if (typeof cleanup === "function") {
          try {
            cleanup();
          } catch {
            // ignore
          }
        }
        teardown(namespace, lease);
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
      teardown(namespace, lease);
      console.warn(
        `[sdk/esm-loader] Failed to load extension "${namespace}" from "${ext.entryUrl}":`,
        error,
      );
      failed.push({
        id: namespace,
        error,
        timedOut: error instanceof ExtensionTimeoutError,
      });
    }
  };

  const valid = (Array.isArray(descriptors) ? descriptors : []).filter(
    (d): d is WorkspaceExtensionDescriptor =>
      Boolean(d) && typeof d === "object",
  );
  const plugins = valid.filter((d) => d.kind !== "theme");
  const themes = valid.filter((d) => d.kind === "theme");

  // Extensions never block each other: every load is isolated and a failure
  // only lands in `failed`. Plugins register before themes (theme:setup).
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
