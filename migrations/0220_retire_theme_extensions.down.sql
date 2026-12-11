-- 0220_retire_theme_extensions.down.sql
-- Restore retired external theme extension tables and snapshotted state from
-- urmail_theme_0220_rollback, then drop the rollback schema.

-- 1. Recreate integration.themes (post-0219 column layout).
CREATE TABLE IF NOT EXISTS integration.themes (
    id                         TEXT PRIMARY KEY,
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
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    install_source             TEXT NOT NULL DEFAULT 'unknown',
    legacy_esm_snapshot        JSONB
);

-- 2. Recreate integration.theme_packages (post-0206 column layout).
CREATE TABLE IF NOT EXISTS integration.theme_packages (
    id                 BIGSERIAL PRIMARY KEY,
    theme_id           TEXT NOT NULL,
    version            TEXT NOT NULL,
    digest             TEXT NOT NULL,
    package_bytes      BYTEA NOT NULL,
    signature          TEXT NOT NULL,
    publisher          TEXT NOT NULL,
    manifest           JSONB NOT NULL,
    installed_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    signature_verified BOOLEAN NOT NULL DEFAULT false,
    UNIQUE (theme_id, version)
);

-- 3. Restore archived data symmetrically from urmail_theme_0220_rollback.
DO $restore$
BEGIN
    IF to_regclass('urmail_theme_0220_rollback.themes') IS NOT NULL THEN
        INSERT INTO integration.themes (
            id, active_version, publisher, manifest, is_builtin, auto_update,
            status, incompatible_reason, checked_core_version,
            was_active_before_incompat, config_encrypted, installed_at,
            updated_at, install_source, legacy_esm_snapshot
        )
        SELECT
            id, active_version, publisher, manifest, is_builtin, auto_update,
            status, incompatible_reason, checked_core_version,
            was_active_before_incompat, config_encrypted, installed_at,
            updated_at, install_source, legacy_esm_snapshot
        FROM urmail_theme_0220_rollback.themes
        ON CONFLICT (id) DO NOTHING;
    END IF;

    -- Guarantee builtin-default exists so theme_options FK restoration succeeds.
    INSERT INTO integration.themes (
        id, active_version, publisher, manifest, is_builtin, auto_update,
        status, install_source
    )
    VALUES (
        'builtin-default',
        '1.0.0',
        'urmail-official',
        '{"schema_version":3,"kind":"theme","class":"base","id":"builtin-default","name":"Default","version":"1.0.0","publisher":"urmail-official"}'::jsonb,
        true,
        false,
        'running',
        'builtin'
    )
    ON CONFLICT (id) DO NOTHING;

    IF to_regclass('urmail_theme_0220_rollback.theme_packages') IS NOT NULL THEN
        INSERT INTO integration.theme_packages (
            id, theme_id, version, digest, package_bytes, signature,
            publisher, manifest, installed_at, signature_verified
        )
        SELECT
            id, theme_id, version, digest, package_bytes, signature,
            publisher, manifest, installed_at, signature_verified
        FROM urmail_theme_0220_rollback.theme_packages
        ON CONFLICT (theme_id, version) DO NOTHING;

        PERFORM setval(
            'integration.theme_packages_id_seq',
            COALESCE((SELECT MAX(id) FROM integration.theme_packages), 1),
            EXISTS (SELECT 1 FROM integration.theme_packages)
        );
    END IF;

    IF to_regclass('urmail_theme_0220_rollback.theme_assignments') IS NOT NULL THEN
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

        INSERT INTO integration.theme_assignments (scope, domain_id, theme_id)
        SELECT scope, domain_id, theme_id
        FROM urmail_theme_0220_rollback.theme_assignments;
    END IF;

    IF to_regclass('urmail_theme_0220_rollback.theme_options') IS NOT NULL THEN
        INSERT INTO integration.theme_options (
            id, scope, domain_id, theme_id, options, options_draft,
            revision, updated_at, legacy_extension_layout
        )
        SELECT
            id, scope, domain_id, theme_id, options, options_draft,
            revision, updated_at, legacy_extension_layout
        FROM urmail_theme_0220_rollback.theme_options
        ON CONFLICT DO NOTHING;

        PERFORM setval(
            'integration.theme_options_id_seq',
            COALESCE((SELECT MAX(id) FROM integration.theme_options), 1),
            EXISTS (SELECT 1 FROM integration.theme_options)
        );
    END IF;

    IF to_regclass('urmail_theme_0220_rollback.appearance_settings') IS NOT NULL THEN
        UPDATE integration.appearance_settings AS cur
        SET theme_id = snap.theme_id,
            draft_theme_id = snap.draft_theme_id,
            user_choice_enabled = snap.user_choice_enabled,
            user_choice_theme_ids = snap.user_choice_theme_ids,
            updated_at = now()
        FROM urmail_theme_0220_rollback.appearance_settings AS snap
        WHERE cur.id = snap.id;
    END IF;
END
$restore$;

-- 4. Re-attach theme_options FK to integration.themes.
DO $fk$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'theme_options_theme_id_fkey'
          AND conrelid = 'integration.theme_options'::regclass
    ) THEN
        ALTER TABLE integration.theme_options
            ADD CONSTRAINT theme_options_theme_id_fkey
            FOREIGN KEY (theme_id) REFERENCES integration.themes(id) ON DELETE CASCADE;
    END IF;
END
$fk$;

-- 5. Restore runtime grants for app, platform, and integration service roles.
DO $grants$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.theme_packages, integration.themes TO %I',
                role_name
            );
            EXECUTE format(
                'GRANT USAGE, SELECT ON SEQUENCE integration.theme_packages_id_seq TO %I',
                role_name
            );
            IF to_regclass('integration.theme_assignments') IS NOT NULL THEN
                EXECUTE format(
                    'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.theme_assignments TO %I',
                    role_name
                );
            END IF;
        END IF;
    END LOOP;
END
$grants$;

-- 6. Drop rollback schema.
DROP SCHEMA IF EXISTS urmail_theme_0220_rollback CASCADE;
