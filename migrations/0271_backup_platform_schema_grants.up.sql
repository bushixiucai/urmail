-- 0271_backup_platform_schema_grants.up.sql
-- Ensure urmail_platform (used by managed Compose pg_dump via SET ROLE) has
-- USAGE/SELECT on all non-system schemas, tables, and sequences, including
-- private rollback schemas such as urmail_theme_0220_rollback and mailserver.

DO $grants$
DECLARE
    s RECORD;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        RETURN;
    END IF;

    FOR s IN
        SELECT nspname
        FROM pg_namespace
        WHERE nspname NOT LIKE 'pg_%'
          AND nspname <> 'information_schema'
    LOOP
        EXECUTE format('GRANT USAGE ON SCHEMA %I TO urmail_platform', s.nspname);
        EXECUTE format('GRANT SELECT ON ALL TABLES IN SCHEMA %I TO urmail_platform', s.nspname);
        EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %I TO urmail_platform', s.nspname);
    END LOOP;

    IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'urmail_theme_0220_rollback') THEN
        ALTER DEFAULT PRIVILEGES IN SCHEMA urmail_theme_0220_rollback
            GRANT SELECT ON TABLES TO urmail_platform;
        ALTER DEFAULT PRIVILEGES IN SCHEMA urmail_theme_0220_rollback
            GRANT USAGE, SELECT ON SEQUENCES TO urmail_platform;
    END IF;
END
$grants$;
