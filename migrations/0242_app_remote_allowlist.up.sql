-- 远程 Provider 的出站白名单（仅超级管理员 + Step-Up 可写）。默认只允许公网 HTTPS（443 / 8443）；
-- 内网主机名 / 网段、非默认端口必须在此显式放行。云元数据 / 链路本地 / 未指定 / 组播地址永远不可放行（代码层强制）。
CREATE TABLE integration.app_remote_allowlist (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  bigint NOT NULL DEFAULT 1,
    plugin_id  text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    kind       text   NOT NULL CHECK (kind IN ('host', 'cidr')),
    value      text   NOT NULL CHECK (length(value) BETWEEN 1 AND 255),
    ports      integer[] NOT NULL DEFAULT '{}'::integer[] CHECK (cardinality(ports) <= 8),
    note       text   NOT NULL DEFAULT '' CHECK (length(note) <= 256),
    created_by bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, plugin_id, kind, value)
);

ALTER TABLE integration.app_remote_allowlist ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.app_remote_allowlist FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.app_remote_allowlist
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.app_remote_allowlist TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.app_remote_allowlist_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
