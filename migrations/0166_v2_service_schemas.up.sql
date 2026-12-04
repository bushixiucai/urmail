-- Create v2 per-service schemas and the read-only mailserver contract schema.
CREATE SCHEMA IF NOT EXISTS identity;
CREATE SCHEMA IF NOT EXISTS provisioning;
CREATE SCHEMA IF NOT EXISTS mailbox;
CREATE SCHEMA IF NOT EXISTS messaging;
CREATE SCHEMA IF NOT EXISTS ai;
CREATE SCHEMA IF NOT EXISTS compliance;
CREATE SCHEMA IF NOT EXISTS integration;
CREATE SCHEMA IF NOT EXISTS ops;
CREATE SCHEMA IF NOT EXISTS mailserver;

-- Grant USAGE, CREATE on each service schema to its corresponding service role
-- when bootstrap roles are present (test databases may omit cluster roles).
DO $$
DECLARE
    pair text[];
    svc_schema text;
    svc_role text;
BEGIN
    FOREACH pair SLICE 1 IN ARRAY ARRAY[
        ARRAY['identity', 'urmail_svc_identity'],
        ARRAY['provisioning', 'urmail_svc_provisioning'],
        ARRAY['mailbox', 'urmail_svc_mailbox'],
        ARRAY['messaging', 'urmail_svc_messaging'],
        ARRAY['ai', 'urmail_svc_ai'],
        ARRAY['compliance', 'urmail_svc_compliance'],
        ARRAY['integration', 'urmail_svc_integration'],
        ARRAY['ops', 'urmail_svc_ops']
    ]
    LOOP
        svc_schema := pair[1];
        svc_role := pair[2];
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = svc_role) THEN
            EXECUTE format('GRANT USAGE, CREATE ON SCHEMA %I TO %I', svc_schema, svc_role);
        END IF;
    END LOOP;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_dovecot') THEN
        GRANT USAGE ON SCHEMA mailserver TO urmail_dovecot;
    END IF;
END
$$;
