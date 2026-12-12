-- 远程服务回调凭据（remote → core，经 /api/plugin/v1/call）。服务端只保存 secret 的 SHA-256；
-- 明文只在创建 / 轮换时返回一次。凭据换取 ≤15 分钟的短期访问令牌（urp_rmt.），令牌携带凭据 ID 与服务代数，
-- 每次使用都会复核凭据未撤销 / 未过期、服务代数未变化，撤销因此立即生效。
CREATE TABLE integration.app_remote_credentials (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id    bigint NOT NULL DEFAULT 1,
    plugin_id    text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    service_id   text   NOT NULL CHECK (service_id ~ '^[a-z][a-z0-9_]{0,39}$'),
    cred_id      text   NOT NULL CHECK (cred_id ~ '^rc_[a-f0-9]{16}$'),
    secret_hash  text   NOT NULL CHECK (secret_hash ~ '^[a-f0-9]{64}$'),
    label        text   NOT NULL DEFAULT '' CHECK (length(label) <= 128),
    scopes       text[] NOT NULL DEFAULT '{}'::text[] CHECK (cardinality(scopes) <= 64),
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz,
    created_by   bigint,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    UNIQUE (tenant_id, cred_id)
);
CREATE INDEX app_remote_credentials_app ON integration.app_remote_credentials (tenant_id, plugin_id, service_id);

ALTER TABLE integration.app_remote_credentials ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.app_remote_credentials FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.app_remote_credentials
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.app_remote_credentials TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.app_remote_credentials_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
