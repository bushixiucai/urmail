-- Caddy custom sites hosting, unified ACME settings, and TLS certificate inventory.

CREATE TABLE acme_settings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    ca_preset text NOT NULL DEFAULT 'letsencrypt'
        CHECK (ca_preset IN ('letsencrypt', 'letsencrypt_staging', 'zerossl', 'custom')),
    directory_url text NOT NULL DEFAULT '',
    contact_email text NOT NULL DEFAULT '',
    eab_kid text NOT NULL DEFAULT '',
    eab_hmac_enc text CHECK (eab_hmac_enc IS NULL OR eab_hmac_enc LIKE 'enc:v1:%'),
    renew_before_days integer NOT NULL DEFAULT 30 CHECK (renew_before_days BETWEEN 1 AND 60),
    default_challenge text NOT NULL DEFAULT 'auto'
        CHECK (default_challenge IN ('auto', 'http01', 'dns01')),
    updated_by bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id)
);

ALTER TABLE acme_settings OWNER TO urmail_platform;
ALTER TABLE acme_settings ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON acme_settings
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
GRANT SELECT, INSERT, UPDATE, DELETE ON acme_settings TO urmail_app;
GRANT USAGE, SELECT ON SEQUENCE acme_settings_id_seq TO urmail_app;

CREATE TABLE tls_certificates (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    name text NOT NULL,
    usage text NOT NULL DEFAULT 'web'
        CHECK (usage IN ('panel', 'mail', 'web', 'wildcard', 'custom')),
    primary_domain text NOT NULL,
    sans text[] NOT NULL DEFAULT '{}',
    source text NOT NULL DEFAULT 'acme_http01'
        CHECK (source IN ('acme_http01', 'acme_dns01', 'uploaded')),
    platform_credential_id bigint REFERENCES platform_dns_credentials(id) ON DELETE SET NULL,
    issuer text NOT NULL DEFAULT '',
    not_before timestamptz,
    not_after timestamptz,
    status text NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'active', 'expiring', 'error', 'expired')),
    auto_renew boolean NOT NULL DEFAULT true,
    last_error text NOT NULL DEFAULT '',
    last_renewed_at timestamptz,
    cert_pem text NOT NULL DEFAULT '',
    key_pem_enc text CHECK (key_pem_enc IS NULL OR key_pem_enc LIKE 'enc:v1:%'),
    cert_path text NOT NULL DEFAULT '',
    key_path text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, primary_domain, usage)
);

ALTER TABLE tls_certificates OWNER TO urmail_platform;
ALTER TABLE tls_certificates ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON tls_certificates
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
GRANT SELECT, INSERT, UPDATE, DELETE ON tls_certificates TO urmail_app;
GRANT USAGE, SELECT ON SEQUENCE tls_certificates_id_seq TO urmail_app;

CREATE TABLE caddy_sites (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    site_key text NOT NULL,
    domain text NOT NULL,
    aliases text[] NOT NULL DEFAULT '{}',
    redirect_aliases boolean NOT NULL DEFAULT false,
    enabled boolean NOT NULL DEFAULT true,
    mode text NOT NULL CHECK (mode IN ('static', 'reverse_proxy')),
    static_spa_fallback boolean NOT NULL DEFAULT false,
    static_browse boolean NOT NULL DEFAULT false,
    static_index_files text[] NOT NULL DEFAULT '{index.html}',
    upstream_url text NOT NULL DEFAULT '',
    preserve_host boolean NOT NULL DEFAULT false,
    insecure_skip_verify boolean NOT NULL DEFAULT false,
    extra_headers_up jsonb NOT NULL DEFAULT '{}'::jsonb,
    extra_headers_down jsonb NOT NULL DEFAULT '{}'::jsonb,
    tls_mode text NOT NULL DEFAULT 'acme_auto'
        CHECK (tls_mode IN ('acme_auto', 'certificate', 'mail_cert', 'http_only')),
    certificate_id bigint REFERENCES tls_certificates(id) ON DELETE SET NULL,
    custom_directives text NOT NULL DEFAULT '',
    dns_mode text NOT NULL DEFAULT 'manual'
        CHECK (dns_mode IN ('provider', 'manual', 'managed')),
    dns_record_type text NOT NULL DEFAULT 'a_aaaa'
        CHECK (dns_record_type IN ('a_aaaa', 'cname')),
    cloudflare_proxied boolean NOT NULL DEFAULT false,
    platform_credential_id bigint REFERENCES platform_dns_credentials(id) ON DELETE SET NULL,
    dns_zone_name text NOT NULL DEFAULT '',
    dns_zone_id text NOT NULL DEFAULT '',
    dns_health_status text NOT NULL DEFAULT 'unknown'
        CHECK (dns_health_status IN ('unknown', 'healthy', 'warning', 'drifted')),
    dns_last_checked_at timestamptz,
    dns_health_detail jsonb,
    created_by bigint,
    updated_by bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, site_key),
    UNIQUE (tenant_id, domain)
);

ALTER TABLE caddy_sites OWNER TO urmail_platform;
ALTER TABLE caddy_sites ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON caddy_sites
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
GRANT SELECT, INSERT, UPDATE, DELETE ON caddy_sites TO urmail_app;
GRANT USAGE, SELECT ON SEQUENCE caddy_sites_id_seq TO urmail_app;

CREATE TABLE caddy_site_routes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    site_id bigint NOT NULL REFERENCES caddy_sites(id) ON DELETE CASCADE,
    sort_order integer NOT NULL DEFAULT 0,
    path_pattern text NOT NULL,
    strip_prefix boolean NOT NULL DEFAULT false,
    route_type text NOT NULL CHECK (route_type IN ('reverse_proxy', 'static', 'redirect')),
    target text NOT NULL,
    options jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX caddy_site_routes_site_sort_idx ON caddy_site_routes (site_id, sort_order, id);

ALTER TABLE caddy_site_routes OWNER TO urmail_platform;
ALTER TABLE caddy_site_routes ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON caddy_site_routes
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
GRANT SELECT, INSERT, UPDATE, DELETE ON caddy_site_routes TO urmail_app;
GRANT USAGE, SELECT ON SEQUENCE caddy_site_routes_id_seq TO urmail_app;
