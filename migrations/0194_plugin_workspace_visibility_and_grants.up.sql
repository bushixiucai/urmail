-- W5 Plugin Visibility Policies & Mailbox Delegated Scope Grants (W-08 / W-10)
CREATE TABLE IF NOT EXISTS integration.plugin_visibility_policies (
    plugin_id TEXT PRIMARY KEY,
    visibility_mode TEXT NOT NULL DEFAULT 'all'
        CHECK (visibility_mode IN ('all', 'domains', 'departments', 'groups', 'custom')),
    domain_ids BIGINT[] NOT NULL DEFAULT '{}'::bigint[],
    department_ids BIGINT[] NOT NULL DEFAULT '{}'::bigint[],
    group_ids BIGINT[] NOT NULL DEFAULT '{}'::bigint[],
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS integration.mailbox_plugin_grants (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 1,
    mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    plugin_id TEXT NOT NULL,
    added_to_workspace BOOLEAN NOT NULL DEFAULT true,
    granted_scopes TEXT[] NOT NULL DEFAULT '{}'::text[],
    granted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, mailbox_id, plugin_id)
);

CREATE INDEX IF NOT EXISTS idx_mailbox_plugin_grants_mailbox
    ON integration.mailbox_plugin_grants (mailbox_id, plugin_id)
    WHERE revoked_at IS NULL;

DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_visibility_policies, integration.mailbox_plugin_grants TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.mailbox_plugin_grants_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END
$$;
