import type { LocalizedMeta } from "@/lib/extension-meta";
import type {
  CapabilityProviderRecord,
  CatalogSourceRecord,
  CatalogUpdateRecord,
  CompatibilityReport,
  FailedContract,
  HookStageSafeMode,
  PermissionDiff,
  PluginActionManifest,
  PluginActionResult,
  PluginManifest,
  PluginPackageVersion,
  PluginRecord,
  PluginRuntimeStatus,
  PluginUISlotManifest,
  TrustedPublisherRecord,
  UpgradePreflightItem,
} from "@/features/openplatform/types";

export type {
  LocalizedMeta,
  CapabilityProviderRecord,
  CatalogSourceRecord,
  CatalogUpdateRecord,
  CompatibilityReport,
  FailedContract,
  HookStageSafeMode,
  PermissionDiff,
  PluginActionManifest,
  PluginActionResult,
  PluginManifest,
  PluginPackageVersion,
  PluginRecord,
  PluginRuntimeStatus,
  PluginUISlotManifest,
  TrustedPublisherRecord,
  UpgradePreflightItem,
};

export interface ExtendedPluginManifest extends PluginManifest {
  readme?: string;
  i18n?: Record<string, LocalizedMeta>;
  host_capabilities?: string[];
  provides_capabilities?: string[];
  capabilities?: string[];
  hooks?: Array<{ stage?: string; name?: string } | string>;
}

export interface ExtendedPluginRecord extends Omit<PluginRecord, "manifest"> {
  manifest?: ExtendedPluginManifest;
  install_source?: string;
  esm_authorized?: boolean;
  esm_authorized_publisher?: string;
  esm_authorized_at?: string;
}

export interface UpgradePreflightReport {
  target_version: string;
  compatible: UpgradePreflightItem[];
  will_disable: UpgradePreflightItem[];
  available_updates: UpgradePreflightItem[];
  theme_compatible?: UpgradePreflightItem[];
  theme_will_disable?: UpgradePreflightItem[];
  theme_available_updates?: UpgradePreflightItem[];
}

export interface CatalogPluginEntry {
  id: string;
  name: string;
  kind?: string;
  publisher?: string;
  description?: string;
  readme?: string;
  i18n?: Record<string, LocalizedMeta>;
  source_id?: number | string;
  source_name?: string;
  version?: string;
  latest_version?: string;
  compatible?: boolean;
  warning_untested?: boolean;
  compatibility_reason?: string;
  installed?: boolean;
  installed_version?: string;
  upgrade_available?: boolean;
  scopes?: string[];
  delegated_scopes?: string[];
  allowed_hosts?: string[];
  host_capabilities?: string[];
  provides_capabilities?: string[];
  release?: {
    version?: string;
    digest?: string;
    scopes?: string[];
    delegated_scopes?: string[];
    allowed_hosts?: string[];
    host_capabilities?: string[];
  };
  releases?: Array<{ version?: string }>;
}

export interface DomainItem {
  id: number;
  name: string;
  domain?: string;
}

export interface PluginConfigResponse {
  config?: Record<string, unknown>;
  configured_secrets?: Record<string, boolean>;
  decryption_reset_required?: boolean;
}

export interface PluginInspectResult {
  manifest: ExtendedPluginManifest;
  publisher?: string;
  signed?: boolean;
  signature_valid?: boolean;
  trusted?: boolean;
  trust_reason?: string;
  compatible?: boolean;
  compatibility_reason?: string;
  failed_contracts?: FailedContract[];
  high_risk_scopes?: string[];
  already_installed?: boolean;
  installed_version?: string;
}

export interface PluginInstallResponse {
  plugin?: ExtendedPluginRecord;
  package?: PluginPackageVersion;
}

export const KNOWN_HIGH_RISK_SCOPES = new Set([
  "auth:challenge:respond",
  "mail:send",
]);

export function getPluginId(p: PluginRecord | ExtendedPluginRecord): string {
  return String(p.plugin_id ?? p.manifest?.id ?? p.id);
}

export function getPluginName(p: PluginRecord | ExtendedPluginRecord): string {
  return p.manifest?.name ?? getPluginId(p);
}

export function getPluginVersion(
  p: PluginRecord | ExtendedPluginRecord,
): string {
  return p.active_version ?? p.version ?? p.manifest?.version ?? "-";
}

export function getHighRiskScopes(
  scopes?: string[],
  delegatedScopes?: string[],
  explicitHighRisk?: string[],
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const s of explicitHighRisk ?? []) {
    if (s && !seen.has(s)) {
      seen.add(s);
      out.push(s);
    }
  }
  for (const s of [...(scopes ?? []), ...(delegatedScopes ?? [])]) {
    if (KNOWN_HIGH_RISK_SCOPES.has(s) && !seen.has(s)) {
      seen.add(s);
      out.push(s);
    }
  }
  return out.sort();
}

export function getRuntimeStatusVariant(
  status?: string,
): "success" | "destructive" | "secondary" {
  if (status === "running") return "success";
  if (status === "degraded") return "destructive";
  return "secondary";
}

export function getActionButtonVariant(
  kind?: string,
): "default" | "destructive" | "outline" {
  if (kind === "primary") return "default";
  if (kind === "danger") return "destructive";
  return "outline";
}

export function getCatalogPluginVersion(entry: CatalogPluginEntry): string {
  return (
    entry.latest_version ??
    entry.version ??
    entry.release?.version ??
    entry.releases?.[0]?.version ??
    "-"
  );
}

export function extractCatalogPluginEntries(
  res:
    | CatalogPluginEntry[]
    | { entries?: CatalogPluginEntry[]; items?: CatalogPluginEntry[] }
    | null
    | undefined,
): CatalogPluginEntry[] {
  if (Array.isArray(res)) return res;
  if (Array.isArray(res?.entries)) return res.entries;
  if (Array.isArray(res?.items)) return res.items;
  return [];
}

export function encodeArrayBufferToBase64(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  const chunkSize = 0x8000;
  let binary = "";
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const chunk = bytes.subarray(i, i + chunkSize);
    binary += String.fromCharCode(...chunk);
  }
  return btoa(binary);
}

const KNOWN_INSTALL_SOURCES = new Set([
  "catalog",
  "upload",
  "cli",
  "bundled",
  "builtin",
]);

export function getInstallSourceI18nKey(source?: string): string | null {
  if (!source) return null;
  const normalized = source.trim().toLowerCase();
  if (!normalized) return null;
  return KNOWN_INSTALL_SOURCES.has(normalized)
    ? `page.plugins.source.${normalized}`
    : "page.plugins.source.unknown";
}
