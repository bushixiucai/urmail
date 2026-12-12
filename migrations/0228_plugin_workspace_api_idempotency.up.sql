-- 工作台数据 API（core:workspace@1）写操作的幂等记录（EX-10）。
--
-- 只保存「谁用哪个 request_id 做了什么、产生了哪个资源」，不保存请求或响应正文：
-- 重放时由服务层按 resource_id 经同一授权路径重新读取资源，因此这里不会成为
-- 任务 / 笔记 / 日程 / 联系人内容的第二份副本。
CREATE TABLE workspace.plugin_api_idempotency (
    tenant_id bigint NOT NULL,
    plugin_id text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 128),
    request_id text NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    op text NOT NULL CHECK (length(op) BETWEEN 1 AND 64),
    principal_mailbox_id bigint NOT NULL DEFAULT 0,
    request_hash text NOT NULL CHECK (length(request_hash) = 64),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done')),
    resource_type text NOT NULL DEFAULT '',
    resource_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    expires_at timestamptz NOT NULL DEFAULT now() + interval '24 hours',
    PRIMARY KEY (tenant_id, plugin_id, request_id)
);
CREATE INDEX plugin_api_idempotency_expiry ON workspace.plugin_api_idempotency (expires_at);

ALTER TABLE workspace.plugin_api_idempotency ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace.plugin_api_idempotency FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON workspace.plugin_api_idempotency
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_workspace'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA workspace TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.plugin_api_idempotency TO %I', role_name);
        END IF;
    END LOOP;
END $$;
