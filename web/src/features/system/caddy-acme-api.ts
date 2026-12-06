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

export interface BasicAuthUser {
  username: string;
  password?: string;
}

export interface SiteSecurityConfig {
  block_sensitive_files: boolean;
  security_headers_preset: "off" | "standard" | "strict";
  static_cache_preset: "off" | "standard" | "aggressive";
  basic_auth: {
    enabled: boolean;
    realm?: string;
    paths?: string[];
    users?: BasicAuthUser[];
  };
  ip_acl: {
    mode: "off" | "allow" | "deny";
    cidrs?: string[];
    paths?: string[];
  };
  hotlink: {
    enabled: boolean;
    allow_empty_referer: boolean;
    allowed_domains?: string[];
    extensions?: string[];
  };
  error_pages?: Record<string, string>;
}

export interface SiteProxyConfig {
  upstreams?: string[];
  lb_policy?: "round_robin" | "least_conn" | "ip_hash" | "first" | "";
  health_uri?: string;
  health_interval?: string;
  health_timeout?: string;
  websocket: boolean;
  dial_timeout?: string;
  read_timeout?: string;
  write_timeout?: string;
  max_body_size?: string;
}

export interface SiteWAFConfig {
  mode: "off" | "detection" | "blocking";
  crs_enabled: boolean;
  rule_groups: {
    sqli: boolean;
    xss: boolean;
    lfi: boolean;
    rce: boolean;
    scanner: boolean;
    protocol: boolean;
  };
  excluded_rule_ids?: number[];
  rate_limit: {
    enabled: boolean;
    requests: number;
    window_seconds: number;
    burst: number;
  };
}

export interface SiteRedirectRule {
  source_host?: string;
  source_path: string;
  target_url: string;
  code: 301 | 302 | 307 | 308;
  keep_path: boolean;
  enabled: boolean;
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
  cert_status?: string;
  cert_not_after?: string | null;
  cert_issuer?: string;
  custom_directives: string;
  dns_mode: "provider" | "manual" | "managed";
  dns_record_type: "a_aaaa" | "cname";
  cloudflare_proxied: boolean;
  platform_credential_id?: number | null;
  dns_zone_name: string;
  dns_zone_id: string;
  dns_health_status: "unknown" | "healthy" | "warning" | "drifted";
  dns_last_checked_at?: string | null;
  remark: string;
  site_group: string;
  force_https: boolean;
  hsts_enabled: boolean;
  hsts_max_age: number;
  hsts_include_subdomains: boolean;
  compression_enabled: boolean;
  disabled_behavior: "maintenance" | "offline";
  maintenance_html: string;
  access_log_enabled: boolean;
  security_config: SiteSecurityConfig;
  proxy_config: SiteProxyConfig;
  waf_config: SiteWAFConfig;
  redirect_rules: SiteRedirectRule[];
  routes: CaddySiteRoute[];
  created_at?: string | null;
  updated_at?: string | null;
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
  extra_headers_up?: Record<string, string>;
  extra_headers_down?: Record<string, string>;
  tls_mode: "acme_auto" | "certificate" | "mail_cert" | "http_only";
  certificate_id?: number | null;
  custom_directives: string;
  dns_mode: "provider" | "manual" | "managed";
  dns_record_type: "a_aaaa" | "cname";
  cloudflare_proxied: boolean;
  platform_credential_id?: number | null;
  dns_zone_name?: string;
  dns_zone_id?: string;
  remark?: string;
  site_group?: string;
  force_https?: boolean;
  hsts_enabled?: boolean;
  hsts_max_age?: number;
  hsts_include_subdomains?: boolean;
  compression_enabled?: boolean;
  disabled_behavior?: "maintenance" | "offline";
  maintenance_html?: string;
  access_log_enabled?: boolean;
  security_config?: SiteSecurityConfig;
  proxy_config?: SiteProxyConfig;
  waf_config?: SiteWAFConfig;
  redirect_rules?: SiteRedirectRule[];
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
    body,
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
      body,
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
      body,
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
      body: { domain },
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

export function getCaddySite(id: number) {
  return request<{ site: CaddySite }>(`/api/v1/system/caddy-sites/${id}`);
}

export function toggleCaddySite(id: number, enabled: boolean) {
  return request<{ site: CaddySite }>(
    `/api/v1/system/caddy-sites/${id}/toggle`,
    {
      method: "PATCH",
      body: { enabled },
    },
  );
}

export interface CaddyCapabilities {
  coraza: boolean;
  ratelimit: boolean;
  caddy_admin_available: boolean;
}

export function getCaddyCapabilities() {
  return request<CaddyCapabilities>("/api/v1/system/caddy-sites/capabilities");
}

export interface ListeningPort {
  port: number;
  address: string;
  protocol: string;
  suggested_url: string;
}

export function getListeningPorts() {
  return request<{ ports: ListeningPort[] }>(
    "/api/v1/system/caddy-sites/listening-ports",
  );
}

export function issueSiteSSL(id: number) {
  return request<{ site: CaddySite; certificate_id: number; status: string }>(
    `/api/v1/system/caddy-sites/${id}/ssl/issue`,
    { method: "POST" },
  );
}

export function uploadSiteSSL(
  id: number,
  body: { cert_pem: string; key_pem: string },
) {
  return request<{ site: CaddySite; certificate_id: number; status: string }>(
    `/api/v1/system/caddy-sites/${id}/ssl/upload`,
    { method: "POST", body },
  );
}

export function createCaddySite(body: CaddySiteInput) {
  return request<{ site: CaddySite }>("/api/v1/system/caddy-sites", {
    method: "POST",
    body,
  });
}

export function updateCaddySite(id: number, body: CaddySiteInput) {
  return request<{ site: CaddySite }>(`/api/v1/system/caddy-sites/${id}`, {
    method: "PUT",
    body,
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
    body,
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
    body,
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

export interface SiteFSEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mod_time: string;
  is_text: boolean;
  is_image: boolean;
}

export interface SiteFSListResponse {
  site_key: string;
  rel_dir: string;
  entries: SiteFSEntry[];
  site_file_count: number;
  site_total_bytes: number;
}

export function fsList(id: number, dir = "") {
  const qs = dir ? `?dir=${encodeURIComponent(dir)}` : "";
  return request<SiteFSListResponse>(
    `/api/v1/system/caddy-sites/${id}/fs/list${qs}`,
  );
}

export interface SiteFSReadResponse {
  path: string;
  size: number;
  encoding: "utf8" | "base64";
  content: string;
  mime: string;
}

export function fsRead(id: number, path: string, asBase64 = false) {
  const qs = new URLSearchParams({ path });
  if (asBase64) qs.set("base64", "1");
  return request<SiteFSReadResponse>(
    `/api/v1/system/caddy-sites/${id}/fs/read?${qs.toString()}`,
  );
}

export function fsDownloadUrl(id: number, path: string) {
  return `/api/v1/system/caddy-sites/${id}/fs/download?path=${encodeURIComponent(path)}`;
}

export function fsExportZipUrl(id: number) {
  return `/api/v1/system/caddy-sites/${id}/fs/export-zip`;
}

export async function fsUpload(id: number, dir: string, files: File[]) {
  const form = new FormData();
  form.append("dir", dir);
  for (const f of files) {
    form.append("files", f);
  }
  return request<{ uploaded: number; paths: string[] }>(
    `/api/v1/system/caddy-sites/${id}/fs/upload`,
    { method: "POST", body: form },
  );
}

export function fsWrite(id: number, path: string, content: string) {
  return request<{ written: boolean; path: string; size: number }>(
    `/api/v1/system/caddy-sites/${id}/fs/write`,
    { method: "PUT", body: { path, content } },
  );
}

export function fsMkdir(id: number, path: string) {
  return request<{ created: boolean; path: string }>(
    `/api/v1/system/caddy-sites/${id}/fs/mkdir`,
    { method: "POST", body: { path } },
  );
}

export function fsRename(id: number, from_path: string, to_path: string) {
  return request<{ renamed: boolean }>(
    `/api/v1/system/caddy-sites/${id}/fs/rename`,
    { method: "POST", body: { from_path, to_path } },
  );
}

export function fsDelete(id: number, paths: string[]) {
  return request<{ deleted: number }>(
    `/api/v1/system/caddy-sites/${id}/fs/delete`,
    { method: "POST", body: { paths } },
  );
}

export function fsCopy(id: number, sources: string[], dest_dir: string) {
  return request<{ copied: number }>(
    `/api/v1/system/caddy-sites/${id}/fs/copy`,
    { method: "POST", body: { sources, dest_dir } },
  );
}

export function fsMove(id: number, sources: string[], dest_dir: string) {
  return request<{ moved: number }>(
    `/api/v1/system/caddy-sites/${id}/fs/move`,
    { method: "POST", body: { sources, dest_dir } },
  );
}

export function fsCompress(id: number, paths: string[], output_path: string) {
  return request<{ compressed: boolean; output_path: string; size: number }>(
    `/api/v1/system/caddy-sites/${id}/fs/compress`,
    { method: "POST", body: { paths, output_path } },
  );
}

export function fsExtract(id: number, archive_path: string, dest_dir: string) {
  return request<{ extracted: number }>(
    `/api/v1/system/caddy-sites/${id}/fs/extract`,
    { method: "POST", body: { archive_path, dest_dir } },
  );
}

export interface SiteRelease {
  id: string;
  created_at: string;
  file_count: number;
  total_bytes: number;
}

export function listSiteReleases(id: number) {
  return request<{ releases: SiteRelease[] }>(
    `/api/v1/system/caddy-sites/${id}/releases`,
  );
}

export function rollbackSiteRelease(id: number, release_id: string) {
  return request<{ rolled_back: boolean; release_id: string }>(
    `/api/v1/system/caddy-sites/${id}/releases/rollback`,
    { method: "POST", body: { release_id } },
  );
}

export interface SiteLogEntry {
  timestamp: string;
  method: string;
  host?: string;
  path: string;
  status: number;
  size: number;
  duration: number;
  remote_ip: string;
  user_agent?: string;
  rule_id?: string;
  message?: string;
}

export interface SiteLogsResponse {
  log_file_present: boolean;
  entries: SiteLogEntry[];
  summary: {
    total_requests: number;
    status_2xx: number;
    status_3xx: number;
    status_4xx: number;
    status_5xx: number;
    waf_blocked: number;
    total_bytes: number;
    top_paths: { path: string; count: number }[];
    top_ips: { ip: string; count: number }[];
  };
}

export function querySiteLogs(
  id: number,
  params?: {
    type?: "access" | "waf";
    status?: string;
    q?: string;
    limit?: number;
  },
) {
  const qs = new URLSearchParams();
  if (params?.type) qs.set("type", params.type);
  if (params?.status) qs.set("status", params.status);
  if (params?.q) qs.set("q", params.q);
  if (params?.limit) qs.set("limit", String(params.limit));
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return request<SiteLogsResponse>(
    `/api/v1/system/caddy-sites/${id}/logs${suffix}`,
  );
}
