-- Revert runtime role grants on preserved extension config/option tables.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            IF to_regclass('integration.plugin_preserved_configs') IS NOT NULL THEN
                EXECUTE format('REVOKE SELECT, INSERT, UPDATE, DELETE ON integration.plugin_preserved_configs FROM %I', role_name);
            END IF;
            IF to_regclass('integration.theme_preserved_options') IS NOT NULL THEN
                EXECUTE format('REVOKE SELECT, INSERT, UPDATE, DELETE ON integration.theme_preserved_options FROM %I', role_name);
            END IF;
        END IF;
    END LOOP;
END
$$;
