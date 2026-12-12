-- 远程调用的小时级聚合统计（仅计数与耗时，不含任何请求 / 响应内容）。
CREATE TABLE integration.app_remote_stats (
    tenant_id       bigint      NOT NULL DEFAULT 1,
    plugin_id       text        NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    service_id      text        NOT NULL,
    bucket          timestamptz NOT NULL,
    calls           integer     NOT NULL DEFAULT 0,
    ok              integer     NOT NULL DEFAULT 0,
    errors          integer     NOT NULL DEFAULT 0,
    blocked         integer     NOT NULL DEFAULT 0,
    timeouts        integer     NOT NULL DEFAULT 0,
    breaker_rejects integer     NOT NULL DEFAULT 0,
    total_ms        bigint      NOT NULL DEFAULT 0,
    max_ms          integer     NOT NULL DEFAULT 0,
    last_error      text        NOT NULL DEFAULT '' CHECK (length(last_error) <= 64),
    PRIMARY KEY (tenant_id, plugin_id, service_id, bucket)
);

ALTER TABLE integration.app_remote_stats ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.app_remote_stats FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.app_remote_stats
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.app_remote_stats TO %I', grantee);
        END IF;
    END LOOP;
END $$;
