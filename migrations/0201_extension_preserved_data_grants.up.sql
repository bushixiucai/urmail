-- Grant runtime roles access to preserved extension config/option tables (0200).
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_preserved_configs, integration.theme_preserved_options TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;
