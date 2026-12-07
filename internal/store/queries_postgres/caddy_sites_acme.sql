-- ACME settings

-- name: GetACMESettings :one
SELECT id, tenant_id, ca_preset, directory_url, contact_email, eab_kid, eab_hmac_enc, renew_before_days, default_challenge, updated_by, created_at, updated_at
FROM acme_settings
WHERE tenant_id = $1;

-- name: UpsertACMESettings :one
INSERT INTO acme_settings (
    tenant_id, ca_preset, directory_url, contact_email, eab_kid, eab_hmac_enc, renew_before_days, default_challenge, updated_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (tenant_id) DO UPDATE
SET ca_preset = EXCLUDED.ca_preset,
    directory_url = EXCLUDED.directory_url,
    contact_email = EXCLUDED.contact_email,
    eab_kid = EXCLUDED.eab_kid,
    eab_hmac_enc = COALESCE(EXCLUDED.eab_hmac_enc, acme_settings.eab_hmac_enc),
    renew_before_days = EXCLUDED.renew_before_days,
    default_challenge = EXCLUDED.default_challenge,
    updated_by = EXCLUDED.updated_by,
    updated_at = now()
RETURNING id, tenant_id, ca_preset, directory_url, contact_email, eab_kid, eab_hmac_enc, renew_before_days, default_challenge, updated_by, created_at, updated_at;

-- name: PlatformGetACMESettings :one
SELECT id, tenant_id, ca_preset, directory_url, contact_email, eab_kid, eab_hmac_enc, renew_before_days, default_challenge, updated_by, created_at, updated_at
FROM acme_settings
WHERE tenant_id = $1;

-- TLS certificates

-- name: ListTLSCertificates :many
SELECT id, tenant_id, name, usage, primary_domain, sans, source, platform_credential_id, issuer, not_before, not_after, status, auto_renew, last_error, last_renewed_at, cert_path, key_path, created_at, updated_at
FROM tls_certificates
WHERE tenant_id = $1
ORDER BY id DESC;

-- name: GetTLSCertificate :one
SELECT id, tenant_id, name, usage, primary_domain, sans, source, platform_credential_id, issuer, not_before, not_after, status, auto_renew, last_error, last_renewed_at, cert_pem, key_pem_enc, cert_path, key_path, created_at, updated_at
FROM tls_certificates
WHERE tenant_id = $1 AND id = $2;

-- name: UpsertTLSCertificate :one
INSERT INTO tls_certificates (
    tenant_id, name, usage, primary_domain, sans, source, platform_credential_id,
    issuer, not_before, not_after, status, auto_renew, last_error, last_renewed_at,
    cert_pem, key_pem_enc, cert_path, key_path
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
ON CONFLICT (tenant_id, primary_domain, usage) DO UPDATE
SET name = EXCLUDED.name,
    sans = EXCLUDED.sans,
    source = EXCLUDED.source,
    platform_credential_id = EXCLUDED.platform_credential_id,
    issuer = EXCLUDED.issuer,
    not_before = EXCLUDED.not_before,
    not_after = EXCLUDED.not_after,
    status = EXCLUDED.status,
    auto_renew = EXCLUDED.auto_renew,
    last_error = EXCLUDED.last_error,
    last_renewed_at = EXCLUDED.last_renewed_at,
    cert_pem = CASE WHEN EXCLUDED.cert_pem <> '' THEN EXCLUDED.cert_pem ELSE tls_certificates.cert_pem END,
    key_pem_enc = COALESCE(EXCLUDED.key_pem_enc, tls_certificates.key_pem_enc),
    cert_path = CASE WHEN EXCLUDED.cert_path <> '' THEN EXCLUDED.cert_path ELSE tls_certificates.cert_path END,
    key_path = CASE WHEN EXCLUDED.key_path <> '' THEN EXCLUDED.key_path ELSE tls_certificates.key_path END,
    updated_at = now()
RETURNING id, tenant_id, name, usage, primary_domain, sans, source, platform_credential_id, issuer, not_before, not_after, status, auto_renew, last_error, last_renewed_at, cert_path, key_path, created_at, updated_at;

-- name: UpdateTLSCertificateStatus :exec
UPDATE tls_certificates
SET issuer = $3,
    not_before = $4,
    not_after = $5,
    status = $6,
    last_error = $7,
    last_renewed_at = $8,
    cert_pem = CASE WHEN $9::text <> '' THEN $9::text ELSE cert_pem END,
    cert_path = CASE WHEN $10::text <> '' THEN $10::text ELSE cert_path END,
    key_path = CASE WHEN $11::text <> '' THEN $11::text ELSE key_path END,
    updated_at = now()
WHERE tenant_id = $1 AND id = $2;

-- name: DeleteTLSCertificate :exec
DELETE FROM tls_certificates
WHERE tenant_id = $1 AND id = $2;

-- name: CountCaddySitesUsingCertificate :one
SELECT count(*) FROM caddy_sites
WHERE tenant_id = $1 AND certificate_id = $2;

-- name: PlatformListRenewableTLSCertificates :many
SELECT id, tenant_id, name, usage, primary_domain, sans, source, platform_credential_id, issuer, not_before, not_after, status, auto_renew, last_error, last_renewed_at, cert_pem, key_pem_enc, cert_path, key_path, created_at, updated_at
FROM tls_certificates
WHERE auto_renew = true AND source IN ('acme_http01', 'acme_dns01')
ORDER BY id ASC;

-- name: PlatformGetTLSCertificate :one
SELECT id, tenant_id, name, usage, primary_domain, sans, source, platform_credential_id, issuer, not_before, not_after, status, auto_renew, last_error, last_renewed_at, cert_pem, key_pem_enc, cert_path, key_path, created_at, updated_at
FROM tls_certificates
WHERE id = $1;

-- name: PlatformUpdateTLSCertificateStatus :exec
-- sqllint:ignore-tenant
UPDATE tls_certificates
SET issuer = $2,
    not_before = $3,
    not_after = $4,
    status = $5,
    last_error = $6,
    last_renewed_at = $7,
    cert_pem = CASE WHEN $8::text <> '' THEN $8::text ELSE cert_pem END,
    cert_path = CASE WHEN $9::text <> '' THEN $9::text ELSE cert_path END,
    key_path = CASE WHEN $10::text <> '' THEN $10::text ELSE key_path END,
    updated_at = now()
WHERE id = $1;

-- Caddy custom sites

-- name: ListCaddySites :many
SELECT id, tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
       static_spa_fallback, static_browse, static_index_files,
       upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
       tls_mode, certificate_id, custom_directives,
       dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
       dns_health_status, dns_last_checked_at, dns_health_detail,
       created_by, updated_by, created_at, updated_at,
       remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
       compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
       security_config, proxy_config, waf_config, redirect_rules
FROM caddy_sites
WHERE tenant_id = $1
ORDER BY id DESC;

-- name: GetCaddySite :one
SELECT id, tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
       static_spa_fallback, static_browse, static_index_files,
       upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
       tls_mode, certificate_id, custom_directives,
       dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
       dns_health_status, dns_last_checked_at, dns_health_detail,
       created_by, updated_by, created_at, updated_at,
       remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
       compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
       security_config, proxy_config, waf_config, redirect_rules
FROM caddy_sites
WHERE tenant_id = $1 AND id = $2;

-- name: CreateCaddySite :one
INSERT INTO caddy_sites (
    tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
    static_spa_fallback, static_browse, static_index_files,
    upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
    tls_mode, certificate_id, custom_directives,
    dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
    remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
    compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
    security_config, proxy_config, waf_config, redirect_rules,
    created_by, updated_by
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10,
    $11, $12, $13, $14, $15,
    $16, $17, $18,
    $19, $20, $21, $22, $23, $24,
    $25, $26, $27, $28, $29, $30,
    $31, $32, $33, $34,
    $35, $36, $37, $38,
    $39, $40
)
RETURNING id, tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
          static_spa_fallback, static_browse, static_index_files,
          upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
          tls_mode, certificate_id, custom_directives,
          dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
          dns_health_status, dns_last_checked_at, dns_health_detail,
          created_by, updated_by, created_at, updated_at,
          remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
          compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
          security_config, proxy_config, waf_config, redirect_rules;

-- name: UpdateCaddySite :one
UPDATE caddy_sites
SET domain = $3,
    aliases = $4,
    redirect_aliases = $5,
    enabled = $6,
    mode = $7,
    static_spa_fallback = $8,
    static_browse = $9,
    static_index_files = $10,
    upstream_url = $11,
    preserve_host = $12,
    insecure_skip_verify = $13,
    extra_headers_up = $14,
    extra_headers_down = $15,
    tls_mode = $16,
    certificate_id = $17,
    custom_directives = $18,
    dns_mode = $19,
    dns_record_type = $20,
    cloudflare_proxied = $21,
    platform_credential_id = $22,
    dns_zone_name = $23,
    dns_zone_id = $24,
    remark = $25,
    site_group = $26,
    force_https = $27,
    hsts_enabled = $28,
    hsts_max_age = $29,
    hsts_include_subdomains = $30,
    compression_enabled = $31,
    disabled_behavior = $32,
    maintenance_html = $33,
    access_log_enabled = $34,
    security_config = $35,
    proxy_config = $36,
    waf_config = $37,
    redirect_rules = $38,
    updated_by = $39,
    updated_at = now()
WHERE tenant_id = $1 AND id = $2
RETURNING id, tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
          static_spa_fallback, static_browse, static_index_files,
          upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
          tls_mode, certificate_id, custom_directives,
          dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
          dns_health_status, dns_last_checked_at, dns_health_detail,
          created_by, updated_by, created_at, updated_at,
          remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
          compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
          security_config, proxy_config, waf_config, redirect_rules;

-- name: UpdateCaddySiteDNSHealth :exec
UPDATE caddy_sites
SET dns_health_status = $3,
    dns_last_checked_at = now(),
    dns_health_detail = $4,
    updated_at = now()
WHERE tenant_id = $1 AND id = $2;

-- name: ToggleCaddySiteEnabled :one
UPDATE caddy_sites
SET enabled = $3,
    updated_by = $4,
    updated_at = now()
WHERE tenant_id = $1 AND id = $2
RETURNING id, tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
          static_spa_fallback, static_browse, static_index_files,
          upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
          tls_mode, certificate_id, custom_directives,
          dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
          dns_health_status, dns_last_checked_at, dns_health_detail,
          created_by, updated_by, created_at, updated_at,
          remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
          compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
          security_config, proxy_config, waf_config, redirect_rules;

-- name: BindCaddySiteCertificate :one
UPDATE caddy_sites
SET tls_mode = $3,
    certificate_id = $4,
    updated_by = $5,
    updated_at = now()
WHERE tenant_id = $1 AND id = $2
RETURNING id, tenant_id, site_key, domain, aliases, redirect_aliases, enabled, mode,
          static_spa_fallback, static_browse, static_index_files,
          upstream_url, preserve_host, insecure_skip_verify, extra_headers_up, extra_headers_down,
          tls_mode, certificate_id, custom_directives,
          dns_mode, dns_record_type, cloudflare_proxied, platform_credential_id, dns_zone_name, dns_zone_id,
          dns_health_status, dns_last_checked_at, dns_health_detail,
          created_by, updated_by, created_at, updated_at,
          remark, site_group, force_https, hsts_enabled, hsts_max_age, hsts_include_subdomains,
          compression_enabled, disabled_behavior, maintenance_html, access_log_enabled,
          security_config, proxy_config, waf_config, redirect_rules;

-- name: DeleteCaddySite :exec
DELETE FROM caddy_sites
WHERE tenant_id = $1 AND id = $2;

-- name: ListCaddySiteRoutes :many
SELECT id, tenant_id, site_id, sort_order, path_pattern, strip_prefix, route_type, target, options, created_at, updated_at
FROM caddy_site_routes
WHERE tenant_id = $1 AND site_id = $2
ORDER BY sort_order ASC, id ASC;

-- name: DeleteCaddySiteRoutes :exec
DELETE FROM caddy_site_routes
WHERE tenant_id = $1 AND site_id = $2;

-- name: InsertCaddySiteRoute :one
INSERT INTO caddy_site_routes (
    tenant_id, site_id, sort_order, path_pattern, strip_prefix, route_type, target, options
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING id, tenant_id, site_id, sort_order, path_pattern, strip_prefix, route_type, target, options, created_at, updated_at;

-- name: PlatformListEnabledCaddySites :many
SELECT cs.id, cs.tenant_id, cs.site_key, cs.domain, cs.aliases, cs.redirect_aliases, cs.enabled, cs.mode,
       cs.static_spa_fallback, cs.static_browse, cs.static_index_files,
       cs.upstream_url, cs.preserve_host, cs.insecure_skip_verify, cs.extra_headers_up, cs.extra_headers_down,
       cs.tls_mode, cs.certificate_id, cs.custom_directives,
       cs.force_https, cs.hsts_enabled, cs.hsts_max_age, cs.hsts_include_subdomains,
       cs.compression_enabled, cs.disabled_behavior, cs.maintenance_html, cs.access_log_enabled,
       cs.security_config, cs.proxy_config, cs.waf_config, cs.redirect_rules,
       coalesce(tc.cert_path, '') AS cert_path,
       coalesce(tc.key_path, '') AS key_path,
       coalesce(tc.status, '') AS cert_status
FROM caddy_sites cs
LEFT JOIN tls_certificates tc ON tc.id = cs.certificate_id
WHERE cs.enabled = true OR cs.disabled_behavior = 'maintenance'
ORDER BY cs.domain ASC;

-- name: PlatformListCaddySiteRoutesBySite :many
SELECT id, tenant_id, site_id, sort_order, path_pattern, strip_prefix, route_type, target, options, created_at, updated_at
FROM caddy_site_routes
WHERE site_id = $1
ORDER BY sort_order ASC, id ASC;
