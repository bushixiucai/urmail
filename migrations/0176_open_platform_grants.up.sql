-- Grant runtime permissions on 0175 open-platform tables to service and app roles.
DO $$
DECLARE
    app_role text;
    svc_schema text;
BEGIN
    FOREACH app_role IN ARRAY ARRAY['urmail_app', 'urmail_platform']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = app_role) THEN
            FOREACH svc_schema IN ARRAY ARRAY['ops', 'messaging', 'integration', 'identity', 'compliance']
            LOOP
                EXECUTE format('GRANT USAGE ON SCHEMA %I TO %I', svc_schema, app_role);
                EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO %I', svc_schema, app_role);
                EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %I TO %I', svc_schema, app_role);
            END LOOP;
        END IF;
    END LOOP;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_ops') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON ops.idempotency_keys TO urmail_svc_ops;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_messaging') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON messaging.transactional_daily_quotas TO urmail_svc_messaging;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_integration') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON integration.marketplace_indexes TO urmail_svc_integration;
        GRANT USAGE, SELECT ON SEQUENCE integration.marketplace_indexes_id_seq TO urmail_svc_integration;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_identity') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON identity.oauth_settings TO urmail_svc_identity;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_compliance') THEN
        GRANT SELECT, INSERT ON compliance.plugin_audit_logs TO urmail_svc_compliance;
        GRANT USAGE, SELECT ON SEQUENCE compliance.plugin_audit_logs_id_seq TO urmail_svc_compliance;
    END IF;
END
$$;
