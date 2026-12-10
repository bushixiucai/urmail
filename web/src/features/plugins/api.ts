import type { QueryClient } from "@tanstack/react-query";
import { request } from "@/lib/api/client";
import {
  extractCatalogPluginEntries,
  type CapabilityProviderRecord,
  type CatalogPluginEntry,
  type CatalogSourceRecord,
  type CatalogUpdateRecord,
  type DomainItem,
  type ExtendedPluginRecord,
  type HookStageSafeMode,
  type PluginActionResult,
  type PluginConfigResponse,
  type PluginInspectResult,
  type PluginInstallResponse,
  type PluginPackageVersion,
  type TrustedPublisherRecord,
  type UpgradePreflightReport,
} from "./types";

/**
 * Step-Up header for the privileged plugin lifecycle routes. Omitted when no
 * token is available yet, so the first attempt of a `useStepUpRetry` flow goes
 * out bare and the backend's 401 `STEP_UP_REQUIRED` drives the prompt.
 */
export function stepUpHeaders(
  stepUpToken?: string,
): { headers: Record<string, string> } | Record<string, never> {
  return stepUpToken ? { headers: { "X-UrMail-Step-Up": stepUpToken } } : {};
}

export interface PluginAttentionFields {
  last_error?: string;
  incompatible_reason?: unknown;
  permission_diff?: unknown;
  status?: string;
  approved_by_operator?: boolean;
}

export function isPluginNeedsAttention(p: PluginAttentionFields): boolean {
  return Boolean(
    p.last_error ||
    p.incompatible_reason ||
    p.permission_diff ||
    p.status === "degraded" ||
    p.status === "disabled_incompatible" ||
    p.status === "pending_reapproval" ||
    p.approved_by_operator === false,
  );
}

export async function invalidateConsolePluginQueries(
  queryClient: QueryClient,
): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: ["console", "context-plugins"] }),
    queryClient.invalidateQueries({
      queryKey: ["console", "context-plugin-updates"],
    }),
  ]);
}

export async function listPlugins(): Promise<{
  plugins: ExtendedPluginRecord[];
  devMode: boolean;
}> {
  const res = await request<
    | { plugins?: ExtendedPluginRecord[]; dev_mode?: boolean }
    | ExtendedPluginRecord[]
  >("/api/open/v1/plugins", { cache: "no-store" });
  const plugins = Array.isArray(res) ? res : (res.plugins ?? []);
  const devMode = Array.isArray(res) ? false : Boolean(res.dev_mode);
  return { plugins, devMode };
}

export async function listSafeMode(): Promise<HookStageSafeMode[]> {
  const res = await request<
    { stages?: HookStageSafeMode[] } | HookStageSafeMode[]
  >("/api/open/v1/plugins/safe-mode", { cache: "no-store" });
  return Array.isArray(res) ? res : (res.stages ?? []);
}

export async function ackSafeMode(
  stage: string,
  stepUpToken: string,
): Promise<void> {
  await request(
    `/api/open/v1/plugins/safe-mode/${encodeURIComponent(stage)}/ack`,
    {
      method: "POST",
      headers: { "X-UrMail-Step-Up": stepUpToken },
      body: {},
    },
  );
}

export interface ESMAuthRecord {
  esm_authorized: boolean;
  esm_authorized_publisher?: string;
  esm_authorized_at?: string;
  esm_authorized_by?: number;
}

export async function authorizePluginESM(
  pluginId: string,
  authorized: boolean,
  stepUpToken: string,
  reason?: string,
): Promise<ESMAuthRecord> {
  return request<ESMAuthRecord>(
    `/api/v1/console/plugins/${encodeURIComponent(pluginId)}/esm-auth`,
    {
      method: "POST",
      headers: { "X-UrMail-Step-Up": stepUpToken },
      body: {
        authorized,
        step_up_token: stepUpToken,
        ...(reason ? { reason } : {}),
      },
    },
  );
}

export interface CatalogSyncAllResult {
  synced: number;
  failed: number;
  last_synced_at?: string;
}

export async function listCatalogEntriesWithMeta(kind = "plugin"): Promise<{
  entries: CatalogPluginEntry[];
  last_synced_at?: string;
}> {
  const res = await request<
    | CatalogPluginEntry[]
    | {
        entries?: CatalogPluginEntry[];
        items?: CatalogPluginEntry[];
        last_synced_at?: string;
      }
  >(`/api/open/v1/catalog/entries?kind=${encodeURIComponent(kind)}`, {
    cache: "no-store",
  });
  return {
    entries: extractCatalogPluginEntries(res),
    last_synced_at: Array.isArray(res) ? undefined : res?.last_synced_at,
  };
}

export async function listCatalogEntries(
  kind = "plugin",
): Promise<CatalogPluginEntry[]> {
  const { entries } = await listCatalogEntriesWithMeta(kind);
  return entries;
}

export async function syncAllCatalogSources(): Promise<CatalogSyncAllResult> {
  return request<CatalogSyncAllResult>("/api/open/v1/catalog/sync-all", {
    method: "POST",
    body: {},
  });
}

export async function listCatalogUpdates(): Promise<CatalogUpdateRecord[]> {
  const res = await request<
    { updates?: CatalogUpdateRecord[] } | CatalogUpdateRecord[]
  >("/api/open/v1/plugins/catalog-updates", { cache: "no-store" });
  return Array.isArray(res) ? res : (res.updates ?? []);
}

export async function installFromCatalog(payload: {
  id: string;
  version?: string;
  source_id?: number | string;
  auto_enable?: boolean;
  stepUpToken?: string;
}): Promise<PluginInstallResponse> {
  const { stepUpToken, ...body } = payload;
  return request<PluginInstallResponse>(
    "/api/open/v1/plugins/install-from-catalog",
    {
      method: "POST",
      ...stepUpHeaders(stepUpToken),
      body,
    },
  );
}

export async function upgradePluginFromCatalog(
  pid: string,
  stepUpToken?: string,
): Promise<{ pendingReapproval: boolean }> {
  const res = await request<{ plugin?: { status?: string } }>(
    `/api/open/v1/plugins/${encodeURIComponent(pid)}/upgrade-from-catalog`,
    {
      method: "POST",
      ...stepUpHeaders(stepUpToken),
      body: {},
    },
  );
  // An upgrade that enlarges permissions is only staged: the old version keeps
  // running until a super admin approves it.
  return { pendingReapproval: res?.plugin?.status === "pending_reapproval" };
}

export async function inspectPluginPackage(
  packageB64: string,
): Promise<PluginInspectResult> {
  return request<PluginInspectResult>("/api/open/v1/plugins/inspect", {
    method: "POST",
    body: { package_b64: packageB64 },
  });
}

export async function uploadPluginPackage(
  packageB64: string,
  stepUpToken: string,
  options?: { auto_enable?: boolean },
): Promise<PluginInstallResponse> {
  return request<PluginInstallResponse>("/api/open/v1/plugins", {
    method: "POST",
    headers: { "X-UrMail-Step-Up": stepUpToken },
    body: {
      package_b64: packageB64,
      ...(options?.auto_enable !== undefined
        ? { auto_enable: options.auto_enable }
        : {}),
    },
  });
}

export async function enablePlugin(
  pid: string,
  stepUpToken?: string,
  payload?: { approved_scopes?: string[]; approved_hosts?: string[] },
): Promise<void> {
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/enable`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: payload ?? {},
  });
}

export async function disablePlugin(pid: string): Promise<void> {
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/disable`, {
    method: "POST",
  });
}

export async function uninstallPlugin(
  pid: string,
  stepUpToken?: string,
  purgeData?: boolean,
): Promise<void> {
  const query = purgeData ? "?purge_data=true" : "";
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}${query}`, {
    method: "DELETE",
    ...stepUpHeaders(stepUpToken),
  });
}

export async function setPluginAutoUpdate(
  pid: string,
  autoUpdate: boolean,
  stepUpToken?: string,
): Promise<void> {
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/auto-update`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: { auto_update: autoUpdate },
  });
}

export async function getPluginConfig(
  pid: string,
): Promise<PluginConfigResponse> {
  return request<PluginConfigResponse>(
    `/api/open/v1/plugins/${encodeURIComponent(pid)}/config`,
    { cache: "no-store" },
  );
}

export async function savePluginConfig(
  pid: string,
  config: Record<string, unknown>,
): Promise<void> {
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/config`, {
    method: "PUT",
    body: config,
  });
}

export async function runPluginAction(
  pid: string,
  actionId: string,
): Promise<PluginActionResult & { error?: string }> {
  return request<PluginActionResult & { error?: string }>(
    `/api/open/v1/plugins/${encodeURIComponent(pid)}/actions/${encodeURIComponent(actionId)}`,
    { method: "POST" },
  );
}

export async function setPluginDomainScope(
  pid: string,
  domainScope: "all" | "selected",
  domainIds: number[],
  stepUpToken?: string,
): Promise<void> {
  await request(
    `/api/open/v1/plugins/${encodeURIComponent(pid)}/domain-scope`,
    {
      method: "PUT",
      ...stepUpHeaders(stepUpToken),
      body: {
        domain_scope: domainScope,
        domain_ids: domainIds,
      },
    },
  );
}

export async function listPluginPackages(
  pid: string,
): Promise<PluginPackageVersion[]> {
  const res = await request<
    { packages?: PluginPackageVersion[] } | PluginPackageVersion[]
  >(`/api/open/v1/plugins/${encodeURIComponent(pid)}/packages`, {
    cache: "no-store",
  });
  return Array.isArray(res) ? res : (res.packages ?? []);
}

export async function rollbackPlugin(
  pid: string,
  version: string,
  stepUpToken?: string,
): Promise<void> {
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/rollback`, {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: { version },
  });
}

export async function restorePlugin(
  pid: string,
  options?: { approveExpanded?: boolean; stepUpToken?: string },
): Promise<void> {
  await request(`/api/open/v1/plugins/${encodeURIComponent(pid)}/restore`, {
    method: "POST",
    ...stepUpHeaders(options?.stepUpToken),
    body: options?.approveExpanded ? { approve_expanded: true } : {},
  });
}

export async function listCatalogSources(): Promise<CatalogSourceRecord[]> {
  const res = await request<
    { sources?: CatalogSourceRecord[] } | CatalogSourceRecord[]
  >("/api/open/v1/plugins/catalog-sources", { cache: "no-store" });
  return Array.isArray(res) ? res : (res.sources ?? []);
}

export async function addCatalogSource(
  payload: {
    name: string;
    index_url: string;
    publisher: string;
    public_key_b64: string;
  },
  stepUpToken?: string,
): Promise<void> {
  await request("/api/open/v1/plugins/catalog-sources", {
    method: "POST",
    ...stepUpHeaders(stepUpToken),
    body: payload,
  });
}

export async function syncCatalogSource(id: string | number): Promise<void> {
  await request(
    `/api/open/v1/plugins/catalog-sources/${encodeURIComponent(String(id))}/sync`,
    {
      method: "POST",
      body: {},
    },
  );
}

export async function deleteCatalogSource(
  id: string | number,
  stepUpToken?: string,
): Promise<void> {
  await request(
    `/api/open/v1/plugins/catalog-sources/${encodeURIComponent(String(id))}`,
    {
      method: "DELETE",
      ...stepUpHeaders(stepUpToken),
    },
  );
}

export async function listTrustedPublishers(): Promise<
  TrustedPublisherRecord[]
> {
  const res = await request<
    { publishers?: TrustedPublisherRecord[] } | TrustedPublisherRecord[]
  >("/api/open/v1/plugins/trusted-publishers", { cache: "no-store" });
  return Array.isArray(res) ? res : (res.publishers ?? []);
}

export async function addTrustedPublisher(
  payload: { publisher: string; public_key_b64: string },
  stepUpToken: string,
): Promise<void> {
  await request("/api/open/v1/plugins/trusted-publishers", {
    method: "POST",
    headers: { "X-UrMail-Step-Up": stepUpToken },
    body: payload,
  });
}

export async function revokeTrustedPublisher(
  publisher: string,
  stepUpToken: string,
): Promise<void> {
  await request(
    `/api/open/v1/plugins/trusted-publishers/${encodeURIComponent(publisher)}/revoke`,
    {
      method: "POST",
      headers: { "X-UrMail-Step-Up": stepUpToken },
      body: {},
    },
  );
}

export async function listCapabilities(): Promise<CapabilityProviderRecord[]> {
  const res = await request<
    { capabilities?: CapabilityProviderRecord[] } | CapabilityProviderRecord[]
  >("/api/open/v1/plugins/capabilities", { cache: "no-store" });
  return Array.isArray(res) ? res : (res.capabilities ?? []);
}

export async function setDefaultCapability(
  capability: string,
  pluginId: string,
): Promise<void> {
  await request(
    `/api/open/v1/plugins/capabilities/${encodeURIComponent(capability)}/default`,
    {
      method: "PUT",
      body: { plugin_id: pluginId },
    },
  );
}

export async function runUpgradePreflightCheck(
  targetVersion: string,
): Promise<UpgradePreflightReport> {
  return request<UpgradePreflightReport>(
    "/api/v1/console/system/upgrade-check",
    {
      method: "POST",
      body: { target_version: targetVersion },
    },
  );
}

export async function listDomains(): Promise<DomainItem[]> {
  const res = await request<{ domains?: DomainItem[] } | DomainItem[]>(
    "/api/v1/domains?page_size=100",
    { cache: "no-store" },
  );
  return Array.isArray(res) ? res : (res.domains ?? []);
}
