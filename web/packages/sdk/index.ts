export {
  createPluginContext,
  createThemeContext,
  type CreateExtensionContextOptions,
  type ExtensionApiClient,
  type ExtensionI18n,
  type ExtensionRouter,
  type ScopedHooks,
  type ScopedRegions,
  type UrMailPluginContext,
  type UrMailThemeContext,
} from "./context";
export {
  RegionRegistry,
  defaultRegionRegistry,
  registerRegionItem,
  type RegionItem,
  type UnmountedRegionDiagnostic,
} from "./regions";
export {
  getActiveTheme,
  resolveTemplate,
  setActiveTheme,
  subscribeActiveTheme,
  type ActiveTheme,
  type ResolveTemplateOptions,
} from "./templates";
export {
  isWorkspaceRoute,
  loadWorkspaceExtensions,
  unloadAllWorkspaceExtensions,
  type LoadWorkspaceExtensionsOptions,
  type LoadWorkspaceExtensionsResult,
  type LoadedExtensionModule,
  type WorkspaceExtensionDescriptor,
} from "./esm-loader";
export {
  getUrmailRuntime,
  initRuntimeBridge,
  registerExtensionDeactivator,
  unloadExtension,
  type UrmailRuntime,
} from "./runtime-bridge";
export * from "./apps";
