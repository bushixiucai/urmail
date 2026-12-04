export interface OpenApiMeta {
  api?: string;
  service: string;
  status: string;
  version?: string;
  tenant_id?: number;
  user_id?: number;
  auth_type?: string;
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

export interface PluginManifest {
  id?: string;
  name?: string;
  description?: string;
  version?: string;
  scopes?: string[];
  homepage_url?: string;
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

export interface SsoProvider {
  id: number;
  tenant_id: number;
  name: string;
  protocol: string;
  enabled: boolean;
  created_at: string;
  updated_at?: string;
}
