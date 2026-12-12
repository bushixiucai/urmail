-- 远程 Provider（M3，EX-06 / EX-07）：应用声明的远程 HTTPS 服务在本租户的运行配置。
-- 清单（remote.service@1）给出默认端点与绑定的契约；本表保存管理员的覆盖端点、启停开关、
-- 回调凭据代数（credential_epoch，撤销时递增使所有未过期回调令牌立即失效）与最近一次连通性测试结果。
CREATE TABLE integration.app_remote_services (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id        bigint NOT NULL DEFAULT 1,
    plugin_id        text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    service_id       text   NOT NULL CHECK (service_id ~ '^[a-z][a-z0-9_]{0,39}$'),
    endpoint         text   NOT NULL DEFAULT '' CHECK (length(endpoint) <= 512),
    enabled          boolean NOT NULL DEFAULT false,
    credential_epoch integer NOT NULL DEFAULT 1 CHECK (credential_epoch >= 1),
    last_test_at     timestamptz,
    last_test_ok     boolean,
    last_test_status text   NOT NULL DEFAULT '' CHECK (length(last_test_status) <= 64),
    last_test_ms     integer,
    updated_by       bigint,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, plugin_id, service_id)
);

ALTER TABLE integration.app_remote_services ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.app_remote_services FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.app_remote_services
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.app_remote_services TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.app_remote_services_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
