-- 远程 Provider 出站请求的 Ed25519 签名密钥（应用 / 租户级）。私钥经 secrets.Box（AES-256-GCM，主密钥派生）
-- 加密后落库，明文只在内存中短暂存在；公钥可经控制台 / API 取得，供远程服务验签。
-- 轮换：新密钥置为 active，旧 active 置为 retiring 并设置 retire_at（宽限期内远程服务仍应接受旧公钥）；
-- 撤销：状态置为 revoked，立即不可再用于签名。
CREATE TABLE integration.app_remote_keys (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id      bigint NOT NULL DEFAULT 1,
    plugin_id      text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    key_id         text   NOT NULL CHECK (key_id ~ '^[A-Za-z0-9_-]{4,64}$'),
    public_key     bytea  NOT NULL CHECK (octet_length(public_key) = 32),
    private_sealed text   NOT NULL CHECK (length(private_sealed) BETWEEN 1 AND 2048),
    state          text   NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'retiring', 'revoked')),
    retire_at      timestamptz,
    revoked_at     timestamptz,
    created_by     bigint,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, plugin_id, key_id)
);
CREATE UNIQUE INDEX app_remote_keys_one_active ON integration.app_remote_keys (tenant_id, plugin_id)
    WHERE state = 'active';

ALTER TABLE integration.app_remote_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.app_remote_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.app_remote_keys
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.app_remote_keys TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.app_remote_keys_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
