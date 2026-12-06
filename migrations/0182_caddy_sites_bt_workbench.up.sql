-- Extend caddy_sites with Baota-panel-grade controls: lifecycle, HTTPS/HSTS,
-- compression, access log, security ACLs, proxy tuning, WAF/rate-limit, and visual redirects.

ALTER TABLE caddy_sites
    ADD COLUMN remark text NOT NULL DEFAULT '',
    ADD COLUMN site_group text NOT NULL DEFAULT '',
    ADD COLUMN force_https boolean NOT NULL DEFAULT true,
    ADD COLUMN hsts_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN hsts_max_age integer NOT NULL DEFAULT 31536000 CHECK (hsts_max_age BETWEEN 0 AND 63072000),
    ADD COLUMN hsts_include_subdomains boolean NOT NULL DEFAULT false,
    ADD COLUMN compression_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN disabled_behavior text NOT NULL DEFAULT 'maintenance' CHECK (disabled_behavior IN ('maintenance', 'offline')),
    ADD COLUMN maintenance_html text NOT NULL DEFAULT '',
    ADD COLUMN access_log_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN security_config jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN proxy_config jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN waf_config jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN redirect_rules jsonb NOT NULL DEFAULT '[]'::jsonb;
