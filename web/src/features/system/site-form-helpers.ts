import type {
  CaddySite,
  CaddySiteInput,
  SiteProxyConfig,
  SiteSecurityConfig,
  SiteWAFConfig,
} from "./caddy-acme-api";

export function defaultSecurityConfig(
  src?: Partial<SiteSecurityConfig>,
): SiteSecurityConfig {
  return {
    block_sensitive_files: src?.block_sensitive_files ?? true,
    security_headers_preset: src?.security_headers_preset ?? "off",
    static_cache_preset: src?.static_cache_preset ?? "off",
    basic_auth: {
      enabled: src?.basic_auth?.enabled ?? false,
      realm: src?.basic_auth?.realm ?? "Restricted Area",
      paths: src?.basic_auth?.paths ?? [],
      users: src?.basic_auth?.users ?? [],
    },
    ip_acl: {
      mode: src?.ip_acl?.mode ?? "off",
      cidrs: src?.ip_acl?.cidrs ?? [],
      paths: src?.ip_acl?.paths ?? [],
    },
    hotlink: {
      enabled: src?.hotlink?.enabled ?? false,
      allow_empty_referer: src?.hotlink?.allow_empty_referer ?? true,
      allowed_domains: src?.hotlink?.allowed_domains ?? [],
      extensions: src?.hotlink?.extensions ?? [
        "png",
        "jpg",
        "jpeg",
        "gif",
        "webp",
        "svg",
      ],
    },
    error_pages: src?.error_pages ?? {},
  };
}

export function defaultProxyConfig(
  src?: Partial<SiteProxyConfig>,
): SiteProxyConfig {
  return {
    upstreams: src?.upstreams ?? [],
    lb_policy: src?.lb_policy ?? "round_robin",
    health_uri: src?.health_uri ?? "",
    health_interval: src?.health_interval ?? "",
    health_timeout: src?.health_timeout ?? "",
    websocket: src?.websocket ?? true,
    dial_timeout: src?.dial_timeout ?? "",
    read_timeout: src?.read_timeout ?? "",
    write_timeout: src?.write_timeout ?? "",
    max_body_size: src?.max_body_size ?? "",
  };
}

export function defaultWAFConfig(src?: Partial<SiteWAFConfig>): SiteWAFConfig {
  return {
    mode: src?.mode ?? "off",
    crs_enabled: src?.crs_enabled ?? true,
    rule_groups: {
      sqli: src?.rule_groups?.sqli ?? true,
      xss: src?.rule_groups?.xss ?? true,
      lfi: src?.rule_groups?.lfi ?? true,
      rce: src?.rule_groups?.rce ?? true,
      scanner: src?.rule_groups?.scanner ?? true,
      protocol: src?.rule_groups?.protocol ?? true,
    },
    excluded_rule_ids: src?.excluded_rule_ids ?? [],
    rate_limit: {
      enabled: src?.rate_limit?.enabled ?? false,
      requests: src?.rate_limit?.requests ?? 120,
      window_seconds: src?.rate_limit?.window_seconds ?? 60,
      burst: src?.rate_limit?.burst ?? 30,
    },
  };
}

export function siteToInput(site: CaddySite): CaddySiteInput {
  return {
    site_key: site.site_key,
    domain: site.domain,
    aliases: site.aliases ?? [],
    redirect_aliases: site.redirect_aliases,
    enabled: site.enabled,
    mode: site.mode,
    static_spa_fallback: site.static_spa_fallback,
    static_browse: site.static_browse,
    static_index_files: site.static_index_files ?? ["index.html"],
    upstream_url: site.upstream_url ?? "",
    preserve_host: site.preserve_host,
    insecure_skip_verify: site.insecure_skip_verify,
    extra_headers_up: site.extra_headers_up ?? {},
    extra_headers_down: site.extra_headers_down ?? {},
    tls_mode: site.tls_mode,
    certificate_id: site.certificate_id ?? null,
    custom_directives: site.custom_directives ?? "",
    dns_mode: site.dns_mode,
    dns_record_type: site.dns_record_type,
    cloudflare_proxied: site.cloudflare_proxied,
    platform_credential_id: site.platform_credential_id ?? null,
    dns_zone_name: site.dns_zone_name ?? "",
    dns_zone_id: site.dns_zone_id ?? "",
    remark: site.remark ?? "",
    site_group: site.site_group ?? "",
    force_https: site.force_https ?? true,
    hsts_enabled: site.hsts_enabled ?? false,
    hsts_max_age: site.hsts_max_age ?? 31536000,
    hsts_include_subdomains: site.hsts_include_subdomains ?? false,
    compression_enabled: site.compression_enabled ?? true,
    disabled_behavior: site.disabled_behavior ?? "maintenance",
    maintenance_html: site.maintenance_html ?? "",
    access_log_enabled: site.access_log_enabled ?? true,
    security_config: defaultSecurityConfig(site.security_config),
    proxy_config: defaultProxyConfig(site.proxy_config),
    waf_config: defaultWAFConfig(site.waf_config),
    redirect_rules: site.redirect_rules ?? [],
    routes: site.routes ?? [],
  };
}

export function certDaysRemaining(notAfter?: string | null): number | null {
  if (!notAfter) return null;
  const ms = new Date(notAfter).getTime();
  if (Number.isNaN(ms)) return null;
  return Math.ceil((ms - Date.now()) / 86400000);
}
