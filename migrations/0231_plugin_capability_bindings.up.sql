-- core:broker@1 (M1-C, EX-14): 能力绑定 = 管理员批准「调用方 → 提供方 + 能力」。
-- 未绑定的能力调用一律拒绝；任一方应用被卸载时绑定随之级联删除（重装后须重新批准）。
CREATE TABLE integration.plugin_capability_bindings (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id          bigint NOT NULL DEFAULT 1,
    caller_plugin_id   text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    provider_plugin_id text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    capability         text   NOT NULL CHECK (capability LIKE 'cap:%' AND length(capability) <= 128),
    status             text   NOT NULL DEFAULT 'approved' CHECK (status IN ('approved', 'revoked')),
    approved_by        bigint,
    approved_at        timestamptz NOT NULL DEFAULT now(),
    revoked_by         bigint,
    revoked_at         timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (caller_plugin_id <> provider_plugin_id),
    UNIQUE (caller_plugin_id, provider_plugin_id, capability)
);
CREATE INDEX plugin_capability_bindings_provider ON integration.plugin_capability_bindings (provider_plugin_id, capability)
    WHERE status = 'approved';

ALTER TABLE integration.plugin_capability_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.plugin_capability_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.plugin_capability_bindings
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_capability_bindings TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.plugin_capability_bindings_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
