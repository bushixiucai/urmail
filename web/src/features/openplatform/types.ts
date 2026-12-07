export interface OpenApiMeta {
  api?: string;
  service: string;
  status: string;
  version?: string;
  tenant_id?: number;
  user_id?: number;
  auth_type?: string;
  role?: string;
}

export interface ApiKeyRecord {
  id: number;
  tenant_id?: number | null;
  created_by_user_id?: number;
  name: string;
  prefix: string;
  scope_level: string;
  scopes: string[];
  ip_allowlist?: string[];
  expires_at?: string | null;
  revoked_at?: string | null;
  last_used_at?: string | null;
  created_at: string;
}

export interface PatRecord {
  id: number;
  tenant_id: number;
  mailbox_id: number;
  user_id: number;
  name: string;
  prefix: string;
  scopes: string[];
  expires_at?: string | null;
  revoked_at?: string | null;
  last_used_at?: string | null;
  created_at: string;
}

export interface OAuthSettings {
  dynamic_registration_enabled: boolean;
  require_operator_approval: boolean;
  updated_at?: string;
}

export interface OAuthClientRecord {
  id: number;
  client_id: string;
  tenant_id?: number | null;
  name: string;
  redirect_uris: string[];
  grant_types: string[];
  allowed_scopes: string[];
  dynamic_registered: boolean;
  approved: boolean;
  confidential: boolean;
  revoked_at?: string | null;
  created_at: string;
}

export interface OAuthAuthorizationSummary {
  client_id: string;
  client_name: string;
  tenant_id: number;
  user_id: number;
  mailbox_id: number;
  scopes: string[];
  authorized_at: string;
  expires_at: string;
}

export interface WebhookEndpoint {
  id: number;
  tenant_id: number;
  url: string;
  event_types: string[];
  enabled: boolean;
  consecutive_failures: number;
  disabled_reason?: string;
  created_at: string;
  updated_at?: string;
}

export interface WebhookDelivery {
  id: number;
  tenant_id: number;
  endpoint_id: number;
  event_id: number;
  event_type: string;
  attempt: number;
  status: string;
  http_status?: number | null;
  error?: string | null;
  next_retry_at?: string | null;
  first_failed_at?: string | null;
  created_at: string;
  delivered_at?: string | null;
}

export interface PluginActionManifest {
  id: string;
  label_key: string;
  kind?: string;
}

export interface PluginUISlotActionManifest {
  type?: string;
  entry?: string;
  iframe_url?: string;
  title_key?: string;
  title?: string;
  method?: string;
  path?: string;
  body?: unknown;
  route?: string;
}

export interface PluginUISlotManifest {
  id?: string;
  slot: string;
  kind?: string;
  label_key?: string;
  label?: string;
  title_key?: string;
  title?: string;
  icon?: string;
  entry?: string;
  iframe_url?: string;
  path?: string;
  sandbox?: string[];
  action?: PluginUISlotActionManifest;
  visible_when?: Record<string, unknown>;
}

export interface PluginManifest {
  id?: string;
  name?: string;
  description?: string;
  version?: string;
  publisher?: string;
  license?: string;
  min_host_version?: string;
  scopes?: string[];
  delegated_scopes?: string[];
  high_risk_scopes?: string[];
  events?: string[];
  allowed_hosts?: string[];
  actions?: PluginActionManifest[];
  ui_slots?: PluginUISlotManifest[];
  homepage_url?: string;
  config_schema?: Record<string, unknown>;
}

export type PluginRuntimeStatus = "running" | "degraded" | "stopped";

export interface FailedContract {
  kind: string;
  id: string;
  required: string;
  actual: string;
}

export interface CompatibilityReport {
  compatible: boolean;
  warning_untested?: boolean;
  failed_contracts?: FailedContract[];
  checked_core_ver?: string;
  checked_at?: string;
}

export interface PermissionDiff {
  added_scopes?: string[];
  added_delegated_scopes?: string[];
  added_host_capabilities?: string[];
  added_allowed_hosts?: string[];
  added_routes?: string[];
  elevated_hooks?: string[];
}

export interface HookStageSafeMode {
  stage: string;
  reason: unknown;
  entered_at: string;
  acked_by?: number | null;
  acked_at?: string | null;
}

export interface UpgradePreflightItem {
  id: string;
  name?: string;
  current_version?: string;
  compatible_version?: string;
  failed_contracts?: FailedContract[];
}

export interface UpgradePreflightReport {
  target_version: string;
  compatible: UpgradePreflightItem[];
  will_disable: UpgradePreflightItem[];
  available_updates: UpgradePreflightItem[];
}

export interface TrustedPublisherRecord {
  publisher: string;
  public_key_b64: string;
  builtin: boolean;
  added_at: string;
  revoked_at?: string | null;
}

export interface CatalogSourceRecord {
  id: number | string;
  name: string;
  index_url: string;
  publisher: string;
  public_key_b64: string;
  enabled: boolean;
  last_synced_at?: string | null;
  last_error?: string;
}

export interface CatalogUpdateRecord {
  id: string;
  kind: string;
  current_version: string;
  source_name: string;
  release: {
    version: string;
    digest: string;
  };
  permission_diff?: PermissionDiff | null;
}

export interface PluginRecord {
  id: string | number;
  plugin_id?: string;
  version?: string;
  active_version?: string;
  image_digest?: string;
  publisher?: string;
  manifest?: PluginManifest;
  approved_by_operator?: boolean;
  approved_scopes?: string[];
  approved_hosts?: string[];
  high_risk_scopes?: string[];
  oauth_client_id?: string;
  enabled: boolean;
  status?: PluginRuntimeStatus | string;
  last_error?: string;
  config?: Record<string, unknown>;
  installed_at?: string;
  updated_at?: string;
  created_at?: string;
  incompatible_reason?: CompatibilityReport | null;
  checked_core_version?: string;
  was_enabled_before_incompat?: boolean;
  approved_host_capabilities?: string[];
  domain_scope?: "all" | "selected";
  domain_ids?: number[];
  auto_update?: boolean;
  warning_untested?: boolean;
  permission_diff?: PermissionDiff | null;
}

export interface CapabilityProviderRecord {
  plugin_id: string;
  version: string;
  capability: string;
  is_default: boolean;
  priority: number;
  enabled: boolean;
  domain_scope: string;
}

export interface PluginPackageVersion {
  id?: number;
  plugin_id: string;
  version: string;
  digest: string;
  signature?: string;
  publisher?: string;
  installed_at: string;
}

export interface PluginActionResult {
  ok: boolean;
  message_key?: string;
  message?: string;
  data?: Record<string, unknown>;
}

export interface MarketplaceEntry {
  id: string;
  kind: string;
  name: string;
  description?: string;
  version?: string;
  image?: string;
  digest?: string;
  scopes?: string[];
  homepage_url?: string;
  client_id?: string;
  source?: string;
  installed?: boolean;
  enabled?: boolean;
  authorized?: boolean;
}

export interface RemoteIndexSubscription {
  id: number;
  name: string;
  index_url: string;
  public_key_b64: string;
  enabled: boolean;
  last_synced_at?: string | null;
  last_error?: string;
  cached_entries?: MarketplaceEntry[];
  created_at: string;
  updated_at?: string;
}

export interface SsoProvider {
  id: number;
  tenant_id: number;
  name: string;
  protocol: string;
  enabled: boolean;
  created_at: string;
  updated_at?: string;
}

export interface LdapSyncRun {
  id: number;
  tenant_id: number;
  provider_id: number;
  status: string;
  users_created: number;
  users_updated: number;
  users_disabled: number;
  error?: string;
  started_at: string;
  finished_at?: string | null;
}

export interface ThemeCompatibilityManifest {
  webmail_api: string;
  theme_sdk?: string;
  urmail_version?: string;
  tested_up_to?: string;
}

export interface ThemeManifest {
  schema_version?: number;
  kind?: string;
  theme_type?: "skin" | "app" | string;
  id?: string;
  name?: string;
  version?: string;
  publisher?: string;
  description?: string;
  license?: string;
  compatibility?: ThemeCompatibilityManifest;
  entry?: string;
  supported_ui_slots?: string[];
  supported_capabilities?: string[];
  csp_connect_src?: string[];
  config_schema?: Record<string, unknown>;
}

export interface ThemeRecord {
  id: string;
  theme_type: "skin" | "app" | string;
  active_version: string;
  publisher?: string;
  manifest?: ThemeManifest;
  is_builtin: boolean;
  auto_update: boolean;
  status: "running" | "stopped" | "disabled_incompatible" | string;
  incompatible_reason?: CompatibilityReport | null;
  checked_core_version?: string;
  was_active_before_incompat?: boolean;
  warning_untested?: boolean;
  tokens?: Record<string, string>;
  installed_at?: string;
  updated_at?: string;
}

export interface ThemeAssignmentRecord {
  scope: "platform" | "domain" | string;
  domain_id?: number | null;
  domain_name?: string;
  theme_id: string;
}

export interface TenantSummary {
  id: number;
  name: string;
  slug?: string;
}

export interface MailboxSummary {
  id: number;
  address: string;
  tenant_id?: number;
}
