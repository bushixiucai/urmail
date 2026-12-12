-- 能力调用 / 自定义事件 / 任务执行的运行记录（M1-C）：只记元数据（谁、对谁、哪个能力或事件、结果码、耗时、字节数），
-- 绝不记录请求 / 响应 / 事件载荷 / 任务 payload 的内容。由调度器周期清理（默认保留 30 天）。
CREATE TABLE integration.plugin_broker_activity (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id        bigint NOT NULL DEFAULT 1,
    occurred_at      timestamptz NOT NULL DEFAULT now(),
    kind             text NOT NULL CHECK (kind IN ('capability_call', 'event_publish', 'event_deliver', 'job_run')),
    plugin_id        text NOT NULL,
    target_plugin_id text,
    subject          text NOT NULL CHECK (length(subject) <= 128),
    mailbox_id       bigint,
    depth            integer NOT NULL DEFAULT 0,
    outcome          text NOT NULL CHECK (length(outcome) <= 64),
    duration_ms      integer NOT NULL DEFAULT 0,
    bytes            integer NOT NULL DEFAULT 0
);
CREATE INDEX plugin_broker_activity_time ON integration.plugin_broker_activity (occurred_at);
CREATE INDEX plugin_broker_activity_plugin ON integration.plugin_broker_activity (plugin_id, occurred_at DESC);

ALTER TABLE integration.plugin_broker_activity ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.plugin_broker_activity FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.plugin_broker_activity
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_broker_activity TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.plugin_broker_activity_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
