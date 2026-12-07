-- 0190_theme_customizer.up.sql
-- Appearance settings (identity, theme selection, user self-selection allowlist, draft/publish),
-- per-theme options, safe binary assets, brand soft-retirement migration, and one-shot
-- replacement of integration.theme_assignments.

CREATE SCHEMA IF NOT EXISTS integration;

-- 1. Platform and per-domain appearance settings (site identity + active/draft theme + user choice).
CREATE TABLE IF NOT EXISTS integration.appearance_settings (
    id                    BIGSERIAL PRIMARY KEY,
    scope                 TEXT NOT NULL CHECK (scope IN ('platform', 'domain')),
    domain_id             BIGINT,
    theme_id              TEXT NOT NULL DEFAULT 'builtin-vellum',
    draft_theme_id        TEXT,
    identity              JSONB NOT NULL DEFAULT '{}'::jsonb,
    identity_draft        JSONB,
    user_choice_enabled   BOOLEAN NOT NULL DEFAULT false,
    user_choice_theme_ids TEXT[] NOT NULL DEFAULT '{}',
    revision              BIGINT NOT NULL DEFAULT 1,
    published_at          TIMESTAMPTZ,
    published_by          BIGINT,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_appearance_settings_platform
    ON integration.appearance_settings (scope)
    WHERE scope = 'platform';

CREATE UNIQUE INDEX IF NOT EXISTS idx_appearance_settings_domain
    ON integration.appearance_settings (scope, domain_id)
    WHERE scope = 'domain' AND domain_id IS NOT NULL;

-- 2. Per-(scope, domain, theme) options (standard + theme-specific custom options, published + draft).
CREATE TABLE IF NOT EXISTS integration.theme_options (
    id            BIGSERIAL PRIMARY KEY,
    scope         TEXT NOT NULL CHECK (scope IN ('platform', 'domain')),
    domain_id     BIGINT,
    theme_id      TEXT NOT NULL REFERENCES integration.themes(id) ON DELETE CASCADE,
    options       JSONB NOT NULL DEFAULT '{}'::jsonb,
    options_draft JSONB,
    revision      BIGINT NOT NULL DEFAULT 1,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_theme_options_platform
    ON integration.theme_options (scope, theme_id)
    WHERE scope = 'platform';

CREATE UNIQUE INDEX IF NOT EXISTS idx_theme_options_domain
    ON integration.theme_options (scope, domain_id, theme_id)
    WHERE scope = 'domain' AND domain_id IS NOT NULL;

-- 3. Content-addressed safe image assets (PNG/JPEG/WebP/ICO only, SVG forbidden, <= 2MB).
CREATE TABLE IF NOT EXISTS integration.appearance_assets (
    sha256     TEXT PRIMARY KEY,
    mime       TEXT NOT NULL CHECK (mime IN (
        'image/png',
        'image/jpeg',
        'image/webp',
        'image/x-icon',
        'image/vnd.microsoft.icon'
    )),
    size_bytes INT NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 2097152),
    bytes      BYTEA NOT NULL,
    created_by BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 4. Migration audit report for legacy brands that could not be uniquely mapped to a mail domain.
CREATE TABLE IF NOT EXISTS integration.appearance_migration_reports (
    id         BIGSERIAL PRIMARY KEY,
    brand_id   BIGINT,
    brand_slug TEXT NOT NULL DEFAULT '',
    brand_name TEXT NOT NULL DEFAULT '',
    reason     TEXT NOT NULL,
    payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 5. Ensure builtin-vellum exists before migrating options/assignments.
INSERT INTO integration.themes (id, theme_type, active_version, publisher, manifest, is_builtin, auto_update, status)
VALUES (
    'builtin-vellum',
    'skin',
    '1.0.0',
    'urmail-official',
    '{"schema_version":1,"kind":"theme","theme_type":"skin","id":"builtin-vellum","name":"Vellum","version":"1.0.0","publisher":"urmail-official"}'::jsonb,
    true,
    false,
    'running'
)
ON CONFLICT (id) DO NOTHING;

-- 6. One-shot data migration from integration.theme_assignments -> integration.appearance_settings.
DO $$
BEGIN
    IF to_regclass('integration.theme_assignments') IS NOT NULL THEN
        INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, published_at, updated_at)
        SELECT scope, domain_id, theme_id, now(), now()
        FROM integration.theme_assignments
        WHERE scope = 'platform'
        ON CONFLICT (scope) WHERE scope = 'platform' DO UPDATE SET
            theme_id = EXCLUDED.theme_id,
            updated_at = now();

        INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, published_at, updated_at)
        SELECT scope, domain_id, theme_id, now(), now()
        FROM integration.theme_assignments
        WHERE scope = 'domain' AND domain_id IS NOT NULL
        ON CONFLICT (scope, domain_id) WHERE scope = 'domain' AND domain_id IS NOT NULL DO UPDATE SET
            theme_id = EXCLUDED.theme_id,
            updated_at = now();
    END IF;
END
$$;

-- Guarantee a platform baseline row exists.
INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, published_at, updated_at)
VALUES ('platform', NULL, 'builtin-vellum', now(), now())
ON CONFLICT (scope) WHERE scope = 'platform' DO NOTHING;

-- 7. Migrate legacy integration.themes.config_encrypted JSON objects into integration.theme_options.
DO $$
DECLARE
    r RECORD;
    parsed JSONB;
BEGIN
    FOR r IN
        SELECT id, config_encrypted
        FROM integration.themes
        WHERE btrim(config_encrypted) <> ''
    LOOP
        BEGIN
            parsed := r.config_encrypted::jsonb;
            IF jsonb_typeof(parsed) = 'object' THEN
                INSERT INTO integration.theme_options (scope, domain_id, theme_id, options, updated_at)
                VALUES ('platform', NULL, r.id, jsonb_build_object('custom', parsed), now())
                ON CONFLICT (scope, theme_id) WHERE scope = 'platform' DO NOTHING;
            END IF;
        EXCEPTION WHEN OTHERS THEN
            -- Ignore non-JSON or encrypted legacy blobs gracefully.
            NULL;
        END;
    END LOOP;
END
$$;

-- 8. Soft-retire public.brands visual fields into integration.appearance_settings.identity.
DO $$
DECLARE
    b RECORD;
    default_identity JSONB;
    matched_domain_id BIGINT;
    matched_count INT;
    brand_identity JSONB;
BEGIN
    IF to_regclass('public.brands') IS NULL THEN
        RETURN;
    END IF;

    -- 8a. Default brand -> platform identity.
    SELECT jsonb_strip_nulls(jsonb_build_object(
        'site_name', NULLIF(btrim(name), ''),
        'logo_url', NULLIF(btrim(COALESCE(logo_url, '')), ''),
        'favicon_url', NULLIF(btrim(COALESCE(favicon_url, '')), ''),
        'primary_color_light', COALESCE(
            NULLIF(btrim(theme->>'primary'), ''),
            NULLIF(btrim(COALESCE(primary_color, '')), '')
        )
    ))
    INTO default_identity
    FROM public.brands
    WHERE slug = 'default'
    LIMIT 1;

    IF default_identity IS NOT NULL AND default_identity <> '{}'::jsonb THEN
        UPDATE integration.appearance_settings
        SET identity = COALESCE(identity, '{}'::jsonb) || default_identity,
            updated_at = now()
        WHERE scope = 'platform';
    END IF;

    -- 8b. Non-default active brands -> map via brand_hosts to public.domains, else report.
    IF to_regclass('public.brand_hosts') IS NOT NULL AND to_regclass('public.domains') IS NOT NULL THEN
        FOR b IN
            SELECT id, slug, name, logo_url, favicon_url, primary_color, theme
            FROM public.brands
            WHERE slug <> 'default' AND status = 'active'
        LOOP
            brand_identity := jsonb_strip_nulls(jsonb_build_object(
                'site_name', NULLIF(btrim(b.name), ''),
                'logo_url', NULLIF(btrim(COALESCE(b.logo_url, '')), ''),
                'favicon_url', NULLIF(btrim(COALESCE(b.favicon_url, '')), ''),
                'primary_color_light', COALESCE(
                    NULLIF(btrim(b.theme->>'primary'), ''),
                    NULLIF(btrim(COALESCE(b.primary_color, '')), '')
                )
            ));

            SELECT count(DISTINCT d.id), min(d.id)
            INTO matched_count, matched_domain_id
            FROM public.brand_hosts bh
            JOIN public.domains d
              ON lower(rtrim(bh.hostname, '.')) = lower(rtrim(d.fqdn, '.'))
              OR lower(rtrim(bh.hostname, '.')) LIKE '%.' || lower(rtrim(d.fqdn, '.'))
            WHERE bh.brand_id = b.id;

            IF matched_count = 1 AND matched_domain_id IS NOT NULL THEN
                INSERT INTO integration.appearance_settings (scope, domain_id, theme_id, identity, published_at, updated_at)
                VALUES ('domain', matched_domain_id, 'builtin-vellum', COALESCE(brand_identity, '{}'::jsonb), now(), now())
                ON CONFLICT (scope, domain_id) WHERE scope = 'domain' AND domain_id IS NOT NULL DO UPDATE SET
                    identity = COALESCE(integration.appearance_settings.identity, '{}'::jsonb) || EXCLUDED.identity,
                    updated_at = now();
            ELSIF COALESCE(NULLIF(btrim(COALESCE(b.logo_url, '')), ''), NULLIF(btrim(COALESCE(b.favicon_url, '')), ''), NULLIF(btrim(COALESCE(b.theme->>'primary', '')), ''), NULLIF(btrim(COALESCE(b.primary_color, '')), '')) IS NOT NULL THEN
                INSERT INTO integration.appearance_migration_reports (brand_id, brand_slug, brand_name, reason, payload)
                VALUES (
                    b.id,
                    b.slug,
                    b.name,
                    CASE WHEN matched_count = 0 THEN 'no_matching_domain' ELSE 'ambiguous_multiple_domains' END,
                    COALESCE(brand_identity, '{}'::jsonb)
                );
            END IF;
        END LOOP;
    END IF;
END
$$;

-- 9. Drop legacy theme_assignments table (one-shot switch).
DROP TABLE IF EXISTS integration.theme_assignments;

-- 10. Runtime grants for app, platform, and integration service roles.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.appearance_settings, integration.theme_options, integration.appearance_assets, integration.appearance_migration_reports TO %I',
                role_name
            );
            EXECUTE format(
                'GRANT USAGE, SELECT ON SEQUENCE integration.appearance_settings_id_seq, integration.theme_options_id_seq, integration.appearance_migration_reports_id_seq TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;
