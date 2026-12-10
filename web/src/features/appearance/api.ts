import { request } from "@/lib/api/client";
import type {
  AppearanceAssetUploadResult,
  AppearanceMigrationReport,
  AppearanceScope,
  AppearanceSettingsRecord,
  AppearanceSettingsResponse,
  AppearanceThemeSummary,
  CatalogEntryRecord,
  SaveAppearanceDraftResponse,
  SiteIdentity,
  ThemeInspectResult,
  ThemeOptionsPayload,
  ThemePackageVersion,
} from "./types";

export async function listAppearanceThemes(): Promise<{
  themes: AppearanceThemeSummary[];
  assignments: Array<{
    scope: string;
    domain_id?: number | null;
    theme_id: string;
  }>;
}> {
  return request("/api/v1/console/appearance/themes", { cache: "no-store" });
}

export async function getAppearanceSettings(
  scope: AppearanceScope,
  domainId?: number | null,
  themeId?: string,
): Promise<AppearanceSettingsResponse> {
  const qs = new URLSearchParams({ scope });
  if (scope === "domain" && domainId) {
    qs.set("domain_id", String(domainId));
  }
  if (themeId) {
    qs.set("theme_id", themeId);
  }
  return request(`/api/v1/console/appearance/settings?${qs.toString()}`, {
    cache: "no-store",
  });
}

export async function saveAppearanceDraft(payload: {
  scope: AppearanceScope;
  domain_id?: number | null;
  theme_id?: string;
  identity_draft?: SiteIdentity;
  options_draft?: ThemeOptionsPayload;
  user_choice_enabled?: boolean;
  user_choice_theme_ids?: string[];
}): Promise<SaveAppearanceDraftResponse> {
  const res = await request<
    SaveAppearanceDraftResponse | AppearanceSettingsRecord
  >("/api/v1/console/appearance/draft", {
    method: "PUT",
    body: payload,
  });
  if (res && typeof res === "object" && "settings" in res && res.settings) {
    return res;
  }
  return { settings: res as AppearanceSettingsRecord };
}

export async function publishAppearance(payload: {
  scope: AppearanceScope;
  domain_id?: number | null;
  expected_revision?: number;
  step_up_token?: string;
}): Promise<AppearanceSettingsRecord> {
  return request("/api/v1/console/appearance/publish", {
    method: "POST",
    body: payload,
  });
}

export async function discardAppearanceDraft(payload: {
  scope: AppearanceScope;
  domain_id?: number | null;
}): Promise<AppearanceSettingsRecord> {
  return request("/api/v1/console/appearance/discard", {
    method: "POST",
    body: payload,
  });
}

export async function resetDomainInheritance(payload: {
  domain_id: number;
  keys?: string[];
}): Promise<void> {
  await request("/api/v1/console/appearance/reset-inheritance", {
    method: "POST",
    body: payload,
  });
}

export async function uploadAppearanceAsset(
  file: File,
): Promise<AppearanceAssetUploadResult> {
  const form = new FormData();
  form.append("file", file);
  return request("/api/v1/console/appearance/assets", {
    method: "POST",
    body: form,
  });
}

export async function listAppearanceMigrationReports(): Promise<{
  reports: AppearanceMigrationReport[];
}> {
  return request("/api/v1/console/appearance/migration-reports", {
    cache: "no-store",
  });
}

export async function dismissAppearanceMigrationReport(
  id?: number,
): Promise<void> {
  const path =
    typeof id === "number" && id > 0
      ? `/api/v1/console/appearance/migration-reports/${id}`
      : "/api/v1/console/appearance/migration-reports";
  await request(path, { method: "DELETE" });
}

export interface CatalogSyncAllResult {
  synced: number;
  failed: number;
  last_synced_at?: string;
}

export async function syncAllCatalogSources(): Promise<CatalogSyncAllResult> {
  return request<CatalogSyncAllResult>("/api/open/v1/catalog/sync-all", {
    method: "POST",
    body: {},
  });
}

export async function listCatalogThemes(): Promise<
  | CatalogEntryRecord[]
  | {
      entries?: CatalogEntryRecord[];
      items?: CatalogEntryRecord[];
      last_synced_at?: string;
    }
> {
  return request("/api/open/v1/catalog/entries?kind=theme", {
    cache: "no-store",
  });
}

export async function listThemeCatalogEntriesWithMeta(): Promise<{
  entries: CatalogEntryRecord[];
  last_synced_at?: string;
}> {
  const res = await listCatalogThemes();
  if (Array.isArray(res)) {
    return { entries: res };
  }
  return {
    entries: Array.isArray(res?.entries)
      ? res.entries
      : Array.isArray(res?.items)
        ? res.items
        : [],
    last_synced_at: res?.last_synced_at,
  };
}

export async function installThemeFromCatalog(
  payload: {
    id: string;
    version?: string;
    source_id?: number | string;
  },
  stepUpToken?: string,
): Promise<unknown> {
  return request("/api/open/v1/themes/install-from-catalog", {
    method: "POST",
    ...(stepUpToken ? { headers: { "X-UrMail-Step-Up": stepUpToken } } : {}),
    body: payload,
  });
}

export async function upgradeThemeFromCatalog(
  payload: {
    id: string;
    version?: string;
    source_id?: number | string;
  },
  stepUpToken?: string,
): Promise<unknown> {
  return request(
    `/api/open/v1/themes/${encodeURIComponent(payload.id)}/upgrade-from-catalog`,
    {
      method: "POST",
      ...(stepUpToken ? { headers: { "X-UrMail-Step-Up": stepUpToken } } : {}),
      body: payload,
    },
  );
}

export async function listThemePackages(
  themeId: string,
): Promise<ThemePackageVersion[]> {
  const res = await request<
    { packages?: ThemePackageVersion[] } | ThemePackageVersion[]
  >(`/api/open/v1/themes/${encodeURIComponent(themeId)}/packages`, {
    cache: "no-store",
  });
  return Array.isArray(res) ? res : (res?.packages ?? []);
}

/** Toggles auto-update; the backend requires super-admin + step-up. */
export async function setThemeAutoUpdate(
  themeId: string,
  autoUpdate: boolean,
  stepUpToken?: string,
): Promise<unknown> {
  return request(
    `/api/open/v1/themes/${encodeURIComponent(themeId)}/auto-update`,
    {
      method: "POST",
      ...(stepUpToken ? { headers: { "X-UrMail-Step-Up": stepUpToken } } : {}),
      body: { auto_update: autoUpdate },
    },
  );
}

export async function rollbackTheme(
  themeId: string,
  version: string,
  stepUpToken: string,
): Promise<unknown> {
  return request(
    `/api/open/v1/themes/${encodeURIComponent(themeId)}/rollback`,
    {
      method: "POST",
      headers: { "X-UrMail-Step-Up": stepUpToken },
      body: { version },
    },
  );
}

export async function inspectThemePackage(
  packageB64: string,
): Promise<ThemeInspectResult> {
  return request<ThemeInspectResult>("/api/open/v1/themes/inspect", {
    method: "POST",
    body: { package_b64: packageB64 },
  });
}

export async function deleteTheme(
  themeId: string,
  stepUpToken: string,
  purgeData?: boolean,
): Promise<void> {
  const query = purgeData ? "?purge_data=true" : "";
  await request(`/api/open/v1/themes/${encodeURIComponent(themeId)}${query}`, {
    method: "DELETE",
    headers: { "X-UrMail-Step-Up": stepUpToken },
  });
}

export interface ThemeESMAuthRecord {
  esm_authorized: boolean;
  esm_authorized_publisher?: string;
  esm_authorized_at?: string;
  esm_authorized_by?: number;
}

export async function authorizeThemeESM(
  themeId: string,
  authorized: boolean,
  stepUpToken: string,
  reason?: string,
): Promise<ThemeESMAuthRecord> {
  return request<ThemeESMAuthRecord>(
    `/api/v1/console/themes/${encodeURIComponent(themeId)}/esm-auth`,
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
