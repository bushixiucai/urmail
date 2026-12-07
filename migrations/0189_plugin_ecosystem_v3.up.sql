-- 0189_plugin_ecosystem_v3.up.sql
-- Plugin & theme ecosystem v3: dual-track version compatibility, per-domain
-- plugin scoping, four-layer hook & capability registries, hook stage safe mode,
-- theme packages/themes/assignments, catalog sources, and trusted publisher audit.

CREATE SCHEMA IF NOT EXISTS integration;

-- 1. Extend integration.plugins with v3 compatibility, capability, hook, and scoping state.
ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS incompatible_reason          JSONB,
    ADD COLUMN IF NOT EXISTS checked_core_version         TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS was_enabled_before_incompat  BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS approved_host_capabilities   TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS approved_hooks               JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS domain_scope                 TEXT NOT NULL DEFAULT 'all'
        CHECK (domain_scope IN ('all', 'selected')),
    ADD COLUMN IF NOT EXISTS auto_update                  BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS safe_mode_ack_at             TIMESTAMPTZ;

-- 2. Per-domain plugin allowlist when domain_scope = 'selected'.
CREATE TABLE IF NOT EXISTS integration.plugin_domain_scopes (
    plugin_id TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    domain_id BIGINT NOT NULL,
    PRIMARY KEY (plugin_id, domain_id)
);

-- 3. Hook stage circuit-breaker / safe-mode state.
CREATE TABLE IF NOT EXISTS integration.hook_stage_safe_mode (
    stage      TEXT PRIMARY KEY,
    reason     JSONB NOT NULL DEFAULT '{}'::jsonb,
    entered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    acked_by   BIGINT,
    acked_at   TIMESTAMPTZ
);

-- 4. Registered plugin hooks per lifecycle stage.
CREATE TABLE IF NOT EXISTS integration.plugin_hooks (
    plugin_id        TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    stage            TEXT NOT NULL,
    contract_version INT NOT NULL DEFAULT 1,
    priority         INT NOT NULL DEFAULT 100,
    timeout_ms       INT NOT NULL DEFAULT 1000,
    fail_policy      TEXT NOT NULL DEFAULT 'fail-open'
        CHECK (fail_policy IN ('fail-open', 'fail-closed')),
    security_critical BOOLEAN NOT NULL DEFAULT false,
    enabled          BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (plugin_id, stage)
);

CREATE INDEX IF NOT EXISTS idx_plugin_hooks_stage_enabled
    ON integration.plugin_hooks (stage, enabled, priority, plugin_id);

-- 5. Plugin-provided host capabilities (capability inversion registry).
CREATE TABLE IF NOT EXISTS integration.plugin_capabilities (
    plugin_id  TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    capability TEXT NOT NULL,
    is_default BOOLEAN NOT NULL DEFAULT false,
    priority   INT NOT NULL DEFAULT 100,
    enabled    BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (plugin_id, capability)
);

-- 6. Signed theme package archive store (multi-version for rollback).
CREATE TABLE IF NOT EXISTS integration.theme_packages (
    id            BIGSERIAL PRIMARY KEY,
    theme_id      TEXT NOT NULL,
    version       TEXT NOT NULL,
    digest        TEXT NOT NULL,
    package_bytes BYTEA NOT NULL,
    signature     TEXT NOT NULL,
    publisher     TEXT NOT NULL,
    manifest      JSONB NOT NULL,
    installed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (theme_id, version)
);

-- 7. Installed themes (skin / app).
CREATE TABLE IF NOT EXISTS integration.themes (
    id                         TEXT PRIMARY KEY,
    theme_type                 TEXT NOT NULL DEFAULT 'skin'
        CHECK (theme_type IN ('skin', 'app')),
    active_version             TEXT NOT NULL DEFAULT '',
    publisher                  TEXT NOT NULL DEFAULT '',
    manifest                   JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_builtin                 BOOLEAN NOT NULL DEFAULT false,
    auto_update                BOOLEAN NOT NULL DEFAULT false,
    status                     TEXT NOT NULL DEFAULT 'stopped',
    incompatible_reason        JSONB,
    checked_core_version       TEXT NOT NULL DEFAULT '',
    was_active_before_incompat BOOLEAN NOT NULL DEFAULT false,
    config_encrypted           TEXT NOT NULL DEFAULT '',
    installed_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 8. Platform and per-domain theme assignments.
CREATE TABLE IF NOT EXISTS integration.theme_assignments (
    scope     TEXT NOT NULL CHECK (scope IN ('platform', 'domain')),
    domain_id BIGINT,
    theme_id  TEXT NOT NULL REFERENCES integration.themes(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_theme_assignments_platform
    ON integration.theme_assignments (scope)
    WHERE scope = 'platform';

CREATE UNIQUE INDEX IF NOT EXISTS idx_theme_assignments_domain
    ON integration.theme_assignments (scope, domain_id)
    WHERE scope = 'domain' AND domain_id IS NOT NULL;

-- 9. Signed catalog index sources for plugins & themes.
CREATE TABLE IF NOT EXISTS integration.catalog_sources (
    id             BIGSERIAL PRIMARY KEY,
    name           TEXT NOT NULL,
    index_url      TEXT NOT NULL UNIQUE,
    publisher      TEXT NOT NULL,
    public_key_b64 TEXT NOT NULL,
    enabled        BOOLEAN NOT NULL DEFAULT true,
    cached_index   JSONB,
    last_synced_at TIMESTAMPTZ,
    last_error     TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 10. Extend existing plugin_trusted_publishers with audit/revocation metadata.
ALTER TABLE integration.plugin_trusted_publishers
    ADD COLUMN IF NOT EXISTS added_by   BIGINT,
    ADD COLUMN IF NOT EXISTS revoked_at TIMESTAMPTZ;

-- 11. Runtime grants for app, platform, and integration service roles.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_domain_scopes, integration.hook_stage_safe_mode, integration.plugin_hooks, integration.plugin_capabilities, integration.theme_packages, integration.themes, integration.theme_assignments, integration.catalog_sources TO %I',
                role_name
            );
            EXECUTE format(
                'GRANT USAGE, SELECT ON SEQUENCE integration.theme_packages_id_seq, integration.catalog_sources_id_seq TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;
