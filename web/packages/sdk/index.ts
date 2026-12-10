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
  DENIED_EXTENSION_API_PREFIXES,
  assertExtensionApiPath,
  createExtensionApiClient,
  guardExtensionApiClient,
  isDeniedExtensionApiPath,
  type ExtensionApiClientOptions,
} from "./extension-api";
export {
  acquireExtensionLease,
  checkExtensionHookRegistration,
  isExtensionNamespace,
  revokeAllExtensionLeases,
  revokeExtensionLease,
  type ExtensionLease,
} from "./extension-leases";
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
  ExtensionTimeoutError,
  getLoadedWorkspaceNamespaces,
  hasLoadedWorkspaceExtensions,
  isWorkspaceRoute,
  loadWorkspaceExtensions,
  unloadAllWorkspaceExtensions,
  type FailedExtensionLoad,
  type LoadWorkspaceExtensionsOptions,
  type LoadWorkspaceExtensionsResult,
  type LoadedExtensionModule,
  type WorkspaceExtensionDescriptor,
} from "./esm-loader";
export {
  isExtensionRuntimeLeaking,
  leaveWorkspace,
  type LeaveWorkspaceOptions,
} from "./leave-workspace";
export {
  EXT_BOOT_STORAGE_KEY,
  EXT_BOOT_IDLE_CLEAR_MS,
  EXT_BOOT_FAILURE_THRESHOLD,
  SAFE_MODE_QUERY_PARAM,
  completeExtensionBoot,
  clearExtensionBootMarker,
  exitSafeModeAndReload,
  noteServerSafeMode,
  resolveExtensionBoot,
  type ExtensionBootDecision,
  type SafeModeReason,
} from "./extension-watchdog";
export {
  getUrmailRuntime,
  initRuntimeBridge,
  registerExtensionDeactivator,
  unloadExtension,
  type UrmailRuntime,
} from "./runtime-bridge";
export {
  CurrentUIContract,
  DefaultUIContract,
  IncompatibleUIContractError,
  checkUIContract,
  declaredUIContract,
  type UIContractCheck,
  type UIContractDeclaration,
} from "./ui-contract";
export * from "./apps";
