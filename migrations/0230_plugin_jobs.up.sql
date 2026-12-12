-- core:jobs@1 (M1-C, EX-21): PostgreSQL 是任务队列的唯一事实源。
-- 调度器用 SELECT ... FOR UPDATE SKIP LOCKED 认领到期任务；执行前以原邮箱主体复核应用启用范围与 scope。
-- payload 是应用自己的数据，只在 jobs 表内存放，不写入审计 / 日志。
CREATE TABLE integration.plugin_jobs (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL DEFAULT 1,
    plugin_id       text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    -- 入队时的邮箱主体；NULL 表示应用级任务（没有成员委托）。邮箱被删除时任务一并清除。
    mailbox_id      bigint,
    -- 任务处理器名，经 on_job 导出分发；不是 WASM 导出名。
    export_name     text   NOT NULL CHECK (length(export_name) BETWEEN 1 AND 64),
    payload         jsonb  NOT NULL DEFAULT '{}'::jsonb CHECK (octet_length(payload::text) <= 131072),
    idempotency_key text   CHECK (idempotency_key IS NULL OR length(idempotency_key) BETWEEN 1 AND 128),
    schedule_kind   text   NOT NULL CHECK (schedule_kind IN ('at', 'cron')),
    cron_expr       text   CHECK (cron_expr IS NULL OR length(cron_expr) <= 128),
    cron_tz         text   NOT NULL DEFAULT 'UTC' CHECK (length(cron_tz) BETWEEN 1 AND 64),
    -- 执行时必须仍然持有的成员委托 scope（入队时已校验持有）。
    required_scopes text[] NOT NULL DEFAULT '{}',
    status          text   NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'canceled')),
    run_at          timestamptz NOT NULL,
    attempt         integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    max_attempts    integer NOT NULL DEFAULT 5 CHECK (max_attempts BETWEEN 1 AND 20),
    run_count       bigint  NOT NULL DEFAULT 0,
    lease_until     timestamptz,
    -- 入队时所处的调用链深度：任务以该深度执行，防止 事件 → 任务 → 事件 的无限环（EX-14，深度 ≤ 3）。
    origin_depth    integer NOT NULL DEFAULT 0 CHECK (origin_depth BETWEEN 0 AND 3),
    -- 因应用繁忙 / 熔断退避而顺延（不消耗重试次数）的起始时间；顺延超过 24 小时视为放弃。
    deferred_since  timestamptz,
    last_error_code text,
    last_error      text,
    last_run_at     timestamptz,
    finished_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((schedule_kind = 'cron') = (cron_expr IS NOT NULL)),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX plugin_jobs_idempotency ON integration.plugin_jobs (plugin_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX plugin_jobs_due ON integration.plugin_jobs (run_at, id) WHERE status = 'queued';
CREATE INDEX plugin_jobs_lease ON integration.plugin_jobs (lease_until) WHERE status = 'running';
CREATE INDEX plugin_jobs_plugin ON integration.plugin_jobs (plugin_id, status);
CREATE INDEX plugin_jobs_mailbox ON integration.plugin_jobs (tenant_id, mailbox_id) WHERE mailbox_id IS NOT NULL;

ALTER TABLE integration.plugin_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.plugin_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.plugin_jobs
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

-- 调度器是跨租户的后台 worker（urmail_platform，BYPASSRLS）；受 RLS 约束的角色只能看到本租户的任务。
DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_jobs TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.plugin_jobs_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
