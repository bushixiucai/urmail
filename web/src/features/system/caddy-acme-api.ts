import { request } from "@/lib/api/client";

export interface ACMESettings {
  ca_preset: "letsencrypt" | "letsencrypt_staging" | "zerossl" | "custom";
  directory_url: string;
  contact_email: string;
  eab_kid: string;
  has_eab_hmac: boolean;
  renew_before_days: number;
  default_challenge: "auto" | "http01" | "dns01";
  updated_at?: string | null;
}

export interface TLSCertificate {
  id: number;
  managed_by?: "db" | "system";
  name: string;
  usage: "panel" | "mail" | "web" | "wildcard" | "custom";
  primary_domain: string;
  sans: string[];
  source: "acme_http01" | "acme_dns01" | "uploaded";
  platform_credential_id?: number | null;
  issuer: string;
  not_before?: string | null;
  not_after?: string | null;
  status: "pending" | "active" | "expiring" | "error" | "expired";
  auto_renew: boolean;
  last_error: string;
  last_renewed_at?: string | null;
  cert_path: string;
}

export interface CaddySiteRoute {
  id?: number;
  sort_order?: number;
  path_pattern: string;
  strip_prefix: boolean;
  route_type: "reverse_proxy" | "static" | "redirect";
  target: string;
  preserve_host?: boolean;
  insecure_skip_verify?: boolean;
  redirect_code?: number;
}

export interface CaddySite {
  id: number;
  site_key: string;
  domain: string;
  aliases: string[];
  redirect_aliases: boolean;
  enabled: boolean;
  mode: "static" | "reverse_proxy";
  static_spa_fallback: boolean;
  static_browse: boolean;
  static_index_files: string[];
  upstream_url: string;
  preserve_host: boolean;
  insecure_skip_verify: boolean;
  extra_headers_up?: Record<string, string>;
  extra_headers_down?: Record<string, string>;
  tls_mode: "acme_auto" | "certificate" | "mail_cert" | "http_only";
  certificate_id?: number | null;
  custom_directives: string;
  dns_mode: "provider" | "manual" | "managed";
  dns_record_type: "a_aaaa" | "cname";
  cloudflare_proxied: boolean;
  platform_credential_id?: number | null;
  dns_zone_name: string;
  dns_zone_id: string;
  dns_health_status: "unknown" | "healthy" | "warning" | "drifted";
  dns_last_checked_at?: string | null;
  routes: CaddySiteRoute[];
}

export interface CaddySiteInput {
  site_key: string;
  domain: string;
  aliases: string[];
  redirect_aliases: boolean;
  enabled: boolean;
  mode: "static" | "reverse_proxy";
  static_spa_fallback: boolean;
  static_browse: boolean;
  static_index_files?: string[];
  upstream_url: string;
  preserve_host: boolean;
  insecure_skip_verify: boolean;
  tls_mode: "acme_auto" | "certificate" | "mail_cert" | "http_only";
  certificate_id?: number | null;
  custom_directives: string;
  dns_mode: "provider" | "manual" | "managed";
  dns_record_type: "a_aaaa" | "cname";
  cloudflare_proxied: boolean;
  platform_credential_id?: number | null;
  dns_zone_name?: string;
  dns_zone_id?: string;
  routes: CaddySiteRoute[];
}

export interface DNSRecordPreview {
  type: string;
  name: string;
  value: string;
  ttl?: number;
  category?: string;
  proxied?: boolean;
}

export interface DNSProbeResponse {
  proxy_allowed: boolean;
  desired_records: DNSRecordPreview[];
  matched_credential?: {
    id: number;
    name: string;
    provider: string;
    zone_id: string;
    zone_name: string;
  } | null;
  plan?: {
    to_create: DNSRecordPreview[];
    to_update: DNSRecordPreview[];
    conflicts: {
      existing: DNSRecordPreview;
      desired: DNSRecordPreview;
      reason: string;
    }[];
  } | null;
}

export interface SiteFilesResponse {
  site_key: string;
  file_count: number;
  total_bytes: number;
  files: { path: string; size: number }[];
}

export function getACMESettings() {
  return request<ACMESettings>("/api/v1/system/acme-settings");
}

export function updateACMESettings(
  body: Partial<ACMESettings> & { eab_hmac?: string },
) {
  return request<ACMESettings>("/api/v1/system/acme-settings", {
    method: "PUT",
    body: JSON.stringify(body),
  });
}

export function listCertificates(usage?: string) {
  const qs = usage ? `?usage=${encodeURIComponent(usage)}` : "";
  return request<{ certificates: TLSCertificate[] }>(
    `/api/v1/system/certificates${qs}`,
  );
}

export function issueCertificate(body: {
  name: string;
  usage: string;
  primary_domain: string;
  sans?: string[];
  challenge: "http01" | "dns01";
  platform_credential_id?: number | null;
  auto_renew?: boolean;
}) {
  return request<{ id: number; status: string }>(
    "/api/v1/system/certificates/issue",
    {
      method: "POST",
      body: JSON.stringify(body),
    },
  );
}

export function uploadCertificate(body: {
  name: string;
  usage: string;
  cert_pem: string;
  key_pem: string;
}) {
  return request<{ id: number; primary_domain: string; status: string }>(
    "/api/v1/system/certificates/upload",
    {
      method: "POST",
      body: JSON.stringify(body),
    },
  );
}

export function renewCertificate(id: number) {
  return request<{ id: number; status: string }>(
    `/api/v1/system/certificates/${id}/renew`,
    {
      method: "POST",
    },
  );
}

export function renewDomainCertificate(domain: string) {
  return request<{ domain: string; status: string }>(
    "/api/v1/system/certificates/renew-domain",
    {
      method: "POST",
      body: JSON.stringify({ domain }),
    },
  );
}

export function deleteCertificate(id: number) {
  return request<{ deleted: boolean }>(`/api/v1/system/certificates/${id}`, {
    method: "DELETE",
  });
}

export function listCaddySites() {
  return request<{ sites: CaddySite[] }>("/api/v1/system/caddy-sites");
}

export function createCaddySite(body: CaddySiteInput) {
  return request<{ site: CaddySite }>("/api/v1/system/caddy-sites", {
    method: "POST",
    body: JSON.stringify(body),
  });
}

export function updateCaddySite(id: number, body: CaddySiteInput) {
  return request<{ site: CaddySite }>(`/api/v1/system/caddy-sites/${id}`, {
    method: "PUT",
    body: JSON.stringify(body),
  });
}

export function deleteCaddySite(id: number, cleanupDNS: boolean) {
  const qs = cleanupDNS ? "?cleanup_dns=true" : "";
  return request<{ deleted: boolean; dns_cleaned: number }>(
    `/api/v1/system/caddy-sites/${id}${qs}`,
    {
      method: "DELETE",
    },
  );
}

export function previewCaddySite(body: CaddySiteInput) {
  return request<{
    valid: boolean;
    validated: boolean;
    skipped: boolean;
    rendered: string;
    error?: string;
  }>("/api/v1/system/caddy-sites/preview", {
    method: "POST",
    body: JSON.stringify(body),
  });
}

export function probeCaddySiteDNS(body: {
  domain: string;
  aliases: string[];
  dns_record_type: "a_aaaa" | "cname";
  cloudflare_proxied: boolean;
  platform_credential_id?: number | null;
}) {
  return request<DNSProbeResponse>("/api/v1/system/caddy-sites/dns-probe", {
    method: "POST",
    body: JSON.stringify(body),
  });
}

export function syncCaddySiteDNS(id: number) {
  return request<{ synced: number; health_status: string }>(
    `/api/v1/system/caddy-sites/${id}/dns-sync`,
    {
      method: "POST",
    },
  );
}

export function checkCaddySiteDNS(id: number) {
  return request<{
    health_status: string;
    checks: { host: string; status: string; proxied: boolean }[];
  }>(`/api/v1/system/caddy-sites/${id}/dns-check`, {
    method: "POST",
  });
}

export async function deployCaddySiteZip(id: number, file: File) {
  const form = new FormData();
  form.append("file", file);
  return request<{
    deployed: boolean;
    result?: { file_count: number; total_bytes: number; stripped: string };
  }>(`/api/v1/system/caddy-sites/${id}/files/deploy-zip`, {
    method: "POST",
    body: form,
  });
}

export function listCaddySiteFiles(id: number) {
  return request<SiteFilesResponse>(`/api/v1/system/caddy-sites/${id}/files`);
}

export function clearCaddySiteFiles(id: number) {
  return request<{ cleared: boolean }>(
    `/api/v1/system/caddy-sites/${id}/files`,
    {
      method: "DELETE",
    },
  );
}
