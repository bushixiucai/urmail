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

export interface PluginManifest {
  id?: string;
  name?: string;
  description?: string;
  version?: string;
  scopes?: string[];
  events?: string[];
  homepage_url?: string;
  config_schema?: Record<string, unknown>;
  platform_config_schema?: Record<string, unknown>;
  ui_slots?: Array<{
    slot: string;
    label_key?: string;
    iframe_url: string;
  }>;
}

export interface TelegramPlatformConfig {
  bot_token_configured: boolean;
  bot_token_masked?: string;
  bot_username?: string;
  mode: "webhook" | "polling";
  webhook_url?: string;
  api_base_url?: string;
  mini_app_url?: string;
  ops_chat_ids?: number[];
}

export interface TelegramPlatformTestResult {
  ok: boolean;
  bot_username?: string;
  mode?: string;
  webhook_synced?: boolean;
}

export interface PluginRecord {
  id: string | number;
  plugin_id?: string;
  version?: string;
  image_digest?: string;
  manifest?: PluginManifest;
  approved_by_operator?: boolean;
  oauth_client_id?: string;
  enabled: boolean;
  tenant_enabled?: boolean;
  config?: Record<string, unknown>;
  installed_at?: string;
  created_at?: string;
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
