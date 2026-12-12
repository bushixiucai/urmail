-- M4 邮件管线 (2.11.0)：after_store 异步通知 / 规则扩展 / 附件扫描 / 归档导出的持久化。
-- 所有租户数据表启用 RLS；跨租户的后台 worker 走 urmail_platform（BYPASSRLS）。

-- 每个应用的管线设置（实例级，仅超级管理员可改）。默认全部关闭：声明了契约也不会被调用，直到管理员启用。
CREATE TABLE integration.plugin_pipeline_settings (
    plugin_id       text PRIMARY KEY REFERENCES integration.plugins(id) ON DELETE CASCADE,
    -- 已启用的阶段：after_store / rule_ext / compose_template / attachment_scan / archive_export。
    stages          text[] NOT NULL DEFAULT '{}'
        CHECK (stages <@ ARRAY['after_store','rule_ext','compose_template','attachment_scan','archive_export']::text[]),
    -- 各阶段单次调用的超时覆盖（毫秒）；0 表示使用契约默认值。
    timeout_ms      integer NOT NULL DEFAULT 0 CHECK (timeout_ms BETWEEN 0 AND 30000),
    -- 附件扫描（deferred 与降级）失败时的策略：open 放行 / closed 隔离。
    scan_fail_mode  text NOT NULL DEFAULT 'open' CHECK (scan_fail_mode IN ('open', 'closed')),
    -- 管理员显式授予「附件内容」访问；没有它，应用永远只拿到元数据与 SHA256。
    content_granted boolean NOT NULL DEFAULT false,
    -- after_store 的预算：每分钟 / 每日最大投递数，防止异常放大。
    max_per_minute  integer NOT NULL DEFAULT 120 CHECK (max_per_minute BETWEEN 1 AND 6000),
    daily_budget    integer NOT NULL DEFAULT 100000 CHECK (daily_budget BETWEEN 1 AND 10000000),
    updated_by      text NOT NULL DEFAULT '',
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- 统一的异步任务队列：after_store / rule_eval / rule_action / attachment_scan。
CREATE TABLE integration.pipeline_tasks (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL,
    mailbox_id      bigint NOT NULL,
    -- rule_eval 是核心自己的任务，没有应用。
    plugin_id       text REFERENCES integration.plugins(id) ON DELETE CASCADE,
    kind            text NOT NULL CHECK (kind IN ('after_store', 'rule_eval', 'rule_action', 'attachment_scan')),
    -- 契约里的声明 id（after_store 的钩子 id、规则动作 id 等）。
    ref             text NOT NULL DEFAULT '' CHECK (length(ref) <= 128),
    -- 幂等键：同一封邮件 + 同一个钩子/动作恒定；(kind, idempotency_key) 唯一，重复入队被忽略。
    idempotency_key text NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
    payload         jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (octet_length(payload::text) <= 65536),
    status          text NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'running', 'succeeded', 'dead', 'canceled')),
    attempt         integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    max_attempts    integer NOT NULL DEFAULT 6 CHECK (max_attempts BETWEEN 1 AND 20),
    next_run_at     timestamptz NOT NULL DEFAULT now(),
    lease_until     timestamptz,
    last_error_code text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX pipeline_tasks_idempotency ON integration.pipeline_tasks (kind, idempotency_key);
CREATE INDEX pipeline_tasks_due ON integration.pipeline_tasks (next_run_at, id) WHERE status = 'pending';
CREATE INDEX pipeline_tasks_lease ON integration.pipeline_tasks (lease_until) WHERE status = 'running';
CREATE INDEX pipeline_tasks_plugin ON integration.pipeline_tasks (plugin_id, kind, status, updated_at DESC);
CREATE INDEX pipeline_tasks_mailbox ON integration.pipeline_tasks (tenant_id, mailbox_id);

-- 成员的应用规则（含应用自定义条件/动作）。纯内建条件/动作的规则仍走 Sieve，不在这里。
CREATE TABLE integration.pipeline_rules (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL,
    mailbox_id  bigint NOT NULL,
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    enabled     boolean NOT NULL DEFAULT true,
    match_mode  text NOT NULL DEFAULT 'all' CHECK (match_mode IN ('all', 'any')),
    conditions  jsonb NOT NULL CHECK (jsonb_typeof(conditions) = 'array' AND octet_length(conditions::text) <= 16384),
    actions     jsonb NOT NULL CHECK (jsonb_typeof(actions) = 'array' AND octet_length(actions::text) <= 16384),
    position    integer NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE
);
CREATE INDEX pipeline_rules_mailbox ON integration.pipeline_rules (tenant_id, mailbox_id, position, id);

-- 附件扫描结果缓存：按 (租户, 应用, sha256)，租户之间不共享，避免泄露「某文件是否出现过」。
CREATE TABLE integration.pipeline_scan_cache (
    tenant_id   bigint NOT NULL,
    plugin_id   text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    sha256      text   NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    verdict     text   NOT NULL CHECK (verdict IN ('clean', 'suspicious', 'infected')),
    reason      text   NOT NULL DEFAULT '' CHECK (length(reason) <= 200),
    scanned_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, plugin_id, sha256)
);
CREATE INDEX pipeline_scan_cache_expiry ON integration.pipeline_scan_cache (expires_at);

-- 扫描发现与隔离记录（供成员/管理员查看与审计）；不含附件内容。
CREATE TABLE integration.pipeline_scan_findings (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL,
    mailbox_id  bigint NOT NULL,
    plugin_id   text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    message_key text   NOT NULL CHECK (length(message_key) <= 255),
    filename    text   NOT NULL DEFAULT '' CHECK (length(filename) <= 255),
    sha256      text   NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    verdict     text   NOT NULL CHECK (verdict IN ('suspicious', 'infected', 'error')),
    reason      text   NOT NULL DEFAULT '' CHECK (length(reason) <= 200),
    action      text   NOT NULL DEFAULT 'none' CHECK (action IN ('none', 'quarantined', 'failed')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX pipeline_scan_findings_dedupe ON integration.pipeline_scan_findings (tenant_id, mailbox_id, plugin_id, message_key, sha256);
CREATE INDEX pipeline_scan_findings_recent ON integration.pipeline_scan_findings (plugin_id, created_at DESC);

DO $$
DECLARE tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['pipeline_tasks', 'pipeline_rules', 'pipeline_scan_cache', 'pipeline_scan_findings'] LOOP
        EXECUTE format('ALTER TABLE integration.%I ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('ALTER TABLE integration.%I FORCE ROW LEVEL SECURITY', tbl);
        EXECUTE format($p$CREATE POLICY tenant_scope ON integration.%I
            USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
            WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)$p$, tbl);
    END LOOP;
END $$;

DO $$
DECLARE grantee text; tbl text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            FOREACH tbl IN ARRAY ARRAY['plugin_pipeline_settings', 'pipeline_tasks', 'pipeline_rules', 'pipeline_scan_cache', 'pipeline_scan_findings'] LOOP
                EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.%I TO %I', tbl, grantee);
            END LOOP;
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.pipeline_tasks_id_seq TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.pipeline_rules_id_seq TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.pipeline_scan_findings_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
