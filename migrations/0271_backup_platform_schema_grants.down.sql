-- 0271_backup_platform_schema_grants.down.sql
-- Revert the explicit urmail_platform backup read grants added in 0271 on
-- urmail_theme_0220_rollback and mailserver.

DO $revoke$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        RETURN;
    END IF;

    IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'urmail_theme_0220_rollback') THEN
        ALTER DEFAULT PRIVILEGES IN SCHEMA urmail_theme_0220_rollback
            REVOKE SELECT ON TABLES FROM urmail_platform;
        ALTER DEFAULT PRIVILEGES IN SCHEMA urmail_theme_0220_rollback
            REVOKE USAGE, SELECT ON SEQUENCES FROM urmail_platform;
        REVOKE USAGE, SELECT ON ALL SEQUENCES IN SCHEMA urmail_theme_0220_rollback FROM urmail_platform;
        REVOKE SELECT ON ALL TABLES IN SCHEMA urmail_theme_0220_rollback FROM urmail_platform;
        REVOKE USAGE ON SCHEMA urmail_theme_0220_rollback FROM urmail_platform;
    END IF;

    IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'mailserver') THEN
        REVOKE USAGE, SELECT ON ALL SEQUENCES IN SCHEMA mailserver FROM urmail_platform;
        REVOKE SELECT ON ALL TABLES IN SCHEMA mailserver FROM urmail_platform;
        REVOKE USAGE ON SCHEMA mailserver FROM urmail_platform;
    END IF;
END
$revoke$;
