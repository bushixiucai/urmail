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
} from "./runtime-bridge";

export interface WorkspaceExtensionDescriptor {
  id: string;
  kind: "plugin" | "theme";
  entryUrl: string;
}

export interface LoadedExtensionModule {
  activate?: (
    ctx: UrMailPluginContext | UrMailThemeContext,
  ) => void | (() => void) | Promise<void | (() => void)>;
  deactivate?: () => void;
  default?: (
    ctx: UrMailPluginContext | UrMailThemeContext,
  ) => void | (() => void) | Promise<void | (() => void)>;
}

export interface LoadWorkspaceExtensionsOptions {
  pathname?: string;
  extensions?: WorkspaceExtensionDescriptor[];
  manifestUrl?: string;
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

  initRuntimeBridge();

  let descriptors = options.extensions;
  if (!descriptors) {
    const fetcher = options.fetcher ?? globalThis.fetch;
    const manifestUrl = options.manifestUrl ?? "/api/v1/workspace/extensions";
    try {
      const res = await fetcher(manifestUrl, {
        method: "GET",
        credentials: "same-origin",
        headers: { Accept: "application/json" },
      });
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

  for (const ext of descriptors) {
    const namespace =
      ext.kind === "theme" ? `theme:${ext.id}` : `plugin:${ext.id}`;
    try {
      const mod = await importer(ext.entryUrl);
      const ctx =
        ext.kind === "theme"
          ? createThemeContext(ext.id, options.contextOptions)
          : createPluginContext(ext.id, options.contextOptions);

      const activateFn = mod.activate ?? mod.default;
      let cleanup: void | (() => void) = undefined;
      if (typeof activateFn === "function") {
        cleanup = await activateFn(ctx);
      }

      if (typeof cleanup === "function") {
        registerExtensionDeactivator(namespace, cleanup);
      } else if (typeof mod.deactivate === "function") {
        registerExtensionDeactivator(namespace, mod.deactivate);
      }

      loaded.push(namespace);
    } catch (error) {
      console.warn(
        `[sdk/esm-loader] Failed to load extension "${namespace}" from "${ext.entryUrl}":`,
        error,
      );
      failed.push({ id: namespace, error });
    }
  }

  return {
    skipped: false,
    loaded,
    failed,
  };
}
