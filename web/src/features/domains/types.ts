export type LifecycleState =
  "pending_dns" | "configuring" | "ready" | "attention" | "disabled";

export type DNSSetupMode = "provider" | "manual" | "managed";

export type DNSHealthStatus = "unknown" | "healthy" | "warning" | "drifted";

export type DNSProviderType = "cloudflare" | "aliyun" | "dnspod" | "tencent";

export type DNSRecordCheckStatus = "ok" | "missing" | "mismatch" | "conflict";

export type DNSConflictAction = "overwrite" | "merge" | "skip";

export interface DomainItem {
  id: number;
  fqdn: string;
  display_fqdn?: string;
  mode: string;
  status: string;
  selector?: string;
  dkim_selector?: string;
  created_at: string;
  verified_at?: string;
  provisioning_state?: string;
  lifecycle_state?: LifecycleState;
  dns_setup_mode?: DNSSetupMode;
  dns_health_status?: DNSHealthStatus;
  dns_last_checked_at?: string;
  dns_health_detail?: DNSCheckResult | unknown;
}

export interface DNSGuidance {
  mx: string;
  spf: string;
  dkim?: string;
  dmarc: string;
  autoconfig?: string;
  autodiscover?: string;
  nameservers?: string[];
  verification_name?: string;
  verification_value?: string;
}

export interface DNSRecordCheck {
  type: string;
  name: string;
  expected: string;
  observed: string[];
  status: DNSRecordCheckStatus;
  required: boolean;
  group?: "required" | "recommended";
  message?: string;
}

export interface DNSCheckResult {
  health_status: DNSHealthStatus;
  checked_at: string;
  records: DNSRecordCheck[];
  advisory?: boolean;
  summary?: string;
}

export interface PlatformDNSCredential {
  id: number;
  tenant_id?: number;
  name: string;
  provider: DNSProviderType | string;
  enabled: boolean;
  verified_at: string;
  created_at: string;
  updated_at: string;
}

export interface DiscoveredRecord {
  type: string;
  name: string;
  value: string;
  ttl?: number;
  priority?: number;
}

export interface DeploymentPreflight {
  hostname: string;
  public_ip?: string;
  ipv6?: string;
  hostname_a_ok: boolean;
  rdns_ok: boolean;
  tls_cert_ok: boolean;
  needs_setup?: boolean;
  domain_count?: number;
  checks?: Record<string, boolean | string>;
}

export interface PlanOptions {
  include_optional?: {
    dmarc?: boolean;
    autoconfig?: boolean;
  };
  conflict_resolutions?: Record<string, DNSConflictAction>;
}

export interface DNSRecord {
  type: string;
  name: string;
  value: string;
  priority?: number;
  ttl?: number;
}

export interface DNSPlanChange {
  kind: string;
  before?: DNSRecord & { id: string };
  after: DNSRecord;
}

export interface DNSPlan {
  id: string;
  kind: string;
  status: string;
  source_digest: string;
  before_records: DNSRecord[];
  desired_records: DNSRecord[];
  changes: {
    actions: DNSPlanChange[];
    conflicts: string[];
  };
  expires_at: string;
  last_error_code?: string | null;
}

export interface DNSCredential {
  id: number;
  tenant_id?: number;
  domain_id?: number;
  platform_credential_id?: number | null;
  provider: string;
  zone_name: string;
  zone_id?: string;
  version: number;
  enabled: boolean;
  verified_at: string | null;
  revoked_at?: string | null;
  updated_at?: string;
}

export interface DomainDetailResponse {
  domain: DomainItem;
  dns_guidance: DNSGuidance;
}

export interface CreateDomainPayload {
  fqdn: string;
  mode?: "delegated" | "managed";
  dns_setup_mode?: DNSSetupMode;
}

export interface CreateDomainResponse {
  domain: DomainItem;
  dns_auto: boolean;
  dns_guidance: DNSGuidance;
}

export interface UpdateDomainPayload {
  mode?: "delegated" | "managed";
  status?: "pending_dns" | "active" | "disabled";
  dns_setup_mode?: DNSSetupMode;
}

export interface DNSProviderCredentialsInput {
  api_token?: string;
  access_key_id?: string;
  access_key_secret?: string;
  token?: string;
}

export interface SavePlatformDNSCredentialPayload {
  name: string;
  provider: DNSProviderType | string;
  credentials: DNSProviderCredentialsInput;
}

export interface ZoneMatchResult {
  matched: boolean;
  zone_name?: string;
  zone_id?: string;
}

export interface BindDomainDNSCredentialPayload {
  platform_credential_id?: number;
  provider?: DNSProviderType | string;
  zone?: string;
  credentials?: DNSProviderCredentialsInput;
  auto_verify?: boolean;
}

export interface PreviewDNSPlanPayload {
  kind: DNSSetupMode | string;
  imported_records?: DiscoveredRecord[];
  reviewed_website_records?: boolean;
  options?: PlanOptions;
}

/**
 * Maps a unified 5-state domain lifecycle value to a Badge variant.
 */
export function domainLifecycleBadgeVariant(
  state: LifecycleState | string | undefined,
): "success" | "warning" | "destructive" | "secondary" | "outline" {
  switch (state) {
    case "ready":
      return "success";
    case "configuring":
      return "warning";
    case "attention":
      return "destructive";
    case "disabled":
      return "secondary";
    case "pending_dns":
    default:
      return "outline";
  }
}

const KNOWN_ONBOARDING_ERROR_CODES = new Set([
  "ONBOARDING_MX_NOT_PROPAGATED",
  "ONBOARDING_TXT_NOT_PROPAGATED",
  "ONBOARDING_NS_NOT_PROPAGATED",
  "ONBOARDING_NS_CONFIG_UNAVAILABLE",
  "ONBOARDING_MANAGED_DNS_CONFIRMATION_REQUIRED",
  "ONBOARDING_CERTIFICATE_UNAVAILABLE",
  "ONBOARDING_CERTIFICATE_UNTRUSTED",
  "ONBOARDING_CERTIFICATE_INVALID",
  "ONBOARDING_AGENT_UNAVAILABLE",
  "ONBOARDING_PROTOCOL_NOT_READY",
  "ONBOARDING_DEPENDENCY_UNAVAILABLE",
  "ONBOARDING_DOMAIN_UNAVAILABLE",
  "ONBOARDING_BOOTSTRAP_NOT_APPLIED",
  "ONBOARDING_GENERATION_UNAPPLIED",
  "ONBOARDING_GENERATION_MISMATCH",
  "ONBOARDING_ENTITLEMENT_NOT_READY",
  "ONBOARDING_READY_REQUIRES_VALIDATION",
]);

/**
 * Translates an internal ONBOARDING_* error code into a human-readable message.
 */
export function formatOnboardingError(
  code: string | undefined | null,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const trimmed = (code ?? "").trim();
  if (!trimmed) return "";
  if (KNOWN_ONBOARDING_ERROR_CODES.has(trimmed)) {
    return t(`domain.onboarding_error.${trimmed}`, { defaultValue: trimmed });
  }
  return trimmed;
}
