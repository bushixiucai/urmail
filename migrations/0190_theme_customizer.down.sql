-- 0190_theme_customizer.down.sql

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

DO $$
BEGIN
    IF to_regclass('integration.appearance_settings') IS NOT NULL THEN
        INSERT INTO integration.theme_assignments (scope, domain_id, theme_id)
        SELECT scope, domain_id, theme_id
        FROM integration.appearance_settings
        WHERE scope = 'platform'
        ON CONFLICT (scope) WHERE scope = 'platform' DO UPDATE SET
            theme_id = EXCLUDED.theme_id;

        INSERT INTO integration.theme_assignments (scope, domain_id, theme_id)
        SELECT scope, domain_id, theme_id
        FROM integration.appearance_settings
        WHERE scope = 'domain' AND domain_id IS NOT NULL
        ON CONFLICT (scope, domain_id) WHERE scope = 'domain' AND domain_id IS NOT NULL DO UPDATE SET
            theme_id = EXCLUDED.theme_id;
    END IF;
END
$$;

DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.theme_assignments TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;

DROP TABLE IF EXISTS integration.appearance_migration_reports;
DROP TABLE IF EXISTS integration.appearance_assets;
DROP TABLE IF EXISTS integration.theme_options;
DROP TABLE IF EXISTS integration.appearance_settings;
