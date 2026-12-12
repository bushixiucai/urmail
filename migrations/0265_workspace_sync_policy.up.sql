-- M5 (2.12.0)：租户策略（设计 §4.6、§10）。租户级单行（tenant_id=1），RLS tenant_scope + FORCE。
-- 所有阈值的硬上限在 DB 层 CHECK，管理员无法把熔断调成「无限」；缺行时各函数回落到同样的默认值。

CREATE TABLE workspace.sync_policy (
    tenant_id bigint PRIMARY KEY,
    writable_enabled         boolean NOT NULL DEFAULT false,
    direct_dav_writable      text NOT NULL DEFAULT 'off' CHECK (direct_dav_writable IN ('off', 'allowlist')),
    direct_dav_hosts         text[] NOT NULL DEFAULT '{}',
    max_items_per_link       integer NOT NULL DEFAULT 10000 CHECK (max_items_per_link BETWEEN 100 AND 50000),
    max_pending_per_link     integer NOT NULL DEFAULT 5000  CHECK (max_pending_per_link BETWEEN 100 AND 50000),
    mass_delete_percent      integer NOT NULL DEFAULT 20 CHECK (mass_delete_percent BETWEEN 1 AND 100),
    mass_delete_floor        integer NOT NULL DEFAULT 10 CHECK (mass_delete_floor BETWEEN 1 AND 500),
    daily_delete_cap         integer NOT NULL DEFAULT 50 CHECK (daily_delete_cap BETWEEN 1 AND 500),
    delete_grace_seconds     integer NOT NULL DEFAULT 600 CHECK (delete_grace_seconds BETWEEN 0 AND 3600),
    poll_interval_seconds    integer NOT NULL DEFAULT 300 CHECK (poll_interval_seconds BETWEEN 60 AND 3600),
    -- Q1=C：调度类编辑的治理与外发限额（SY-43 / SY-44 / SY-49）
    scheduling_edit_enabled  boolean NOT NULL DEFAULT true,
    notify_grace_seconds     integer NOT NULL DEFAULT 120  CHECK (notify_grace_seconds BETWEEN 0 AND 900),
    notify_daily_recipients_mailbox integer NOT NULL DEFAULT 100  CHECK (notify_daily_recipients_mailbox BETWEEN 1 AND 500),
    notify_daily_recipients_tenant  integer NOT NULL DEFAULT 2000 CHECK (notify_daily_recipients_tenant  BETWEEN 1 AND 20000),
    notify_cold_recipients_daily    integer NOT NULL DEFAULT 20   CHECK (notify_cold_recipients_daily    BETWEEN 0 AND 100),
    notify_burst_recipients_10m     integer NOT NULL DEFAULT 30   CHECK (notify_burst_recipients_10m     BETWEEN 1 AND 200),
    notify_breaker_recipients_1h    integer NOT NULL DEFAULT 200  CHECK (notify_breaker_recipients_1h    BETWEEN 10 AND 1000),
    notify_batch_max_events         integer NOT NULL DEFAULT 20   CHECK (notify_batch_max_events         BETWEEN 1 AND 50),
    updated_by bigint,
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE workspace.sync_policy ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace.sync_policy FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON workspace.sync_policy
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

-- 后台 worker 与管理端使用 urmail_platform（BYPASSRLS）；受 RLS 约束的角色只能读到本租户的策略。
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_app') THEN
        GRANT USAGE ON SCHEMA workspace TO urmail_app;
        GRANT SELECT ON workspace.sync_policy TO urmail_app;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT USAGE ON SCHEMA workspace TO urmail_platform;
        GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.sync_policy TO urmail_platform;
    END IF;
END $$;

-- 策略读取器：属主 urmail_platform（BYPASSRLS），因此不受 FORCE RLS 与调用者 GUC 的影响——
-- 触发器内的开关（调度开关、积压上限、撤销窗口）必须在任意写入上下文里都读到真实策略，缺 GUC 时不能静默回落为放行。
-- 只对触发器的属主角色开放执行权限；按调用者传入的租户 id 取值，不对外暴露。
CREATE FUNCTION public.urmail_workspace_sync_policy(p_tenant_id bigint) RETURNS workspace.sync_policy
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT * FROM workspace.sync_policy WHERE tenant_id = p_tenant_id $$;
REVOKE EXECUTE ON FUNCTION public.urmail_workspace_sync_policy(bigint) FROM PUBLIC;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        ALTER FUNCTION public.urmail_workspace_sync_policy(bigint) OWNER TO urmail_platform;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_migrate') THEN
        GRANT EXECUTE ON FUNCTION public.urmail_workspace_sync_policy(bigint) TO urmail_migrate;
    END IF;
END $$;

-- 0261 占位函数换成读取策略的版本（缺行回落到同样的默认值）。
CREATE OR REPLACE FUNCTION workspace.sync_delete_grace(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT coalesce((public.urmail_workspace_sync_policy(p_tenant_id)).delete_grace_seconds, 600) $$;

CREATE OR REPLACE FUNCTION workspace.sync_notify_grace(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT coalesce((public.urmail_workspace_sync_policy(p_tenant_id)).notify_grace_seconds, 120) $$;

CREATE OR REPLACE FUNCTION workspace.sync_max_pending(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT coalesce((public.urmail_workspace_sync_policy(p_tenant_id)).max_pending_per_link, 5000) $$;

-- 调度类编辑开关（SY-49）：供 0268 的守卫触发器读取；缺行回落为开启。
CREATE FUNCTION workspace.sync_scheduling_enabled(p_tenant_id bigint) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT coalesce((public.urmail_workspace_sync_policy(p_tenant_id)).scheduling_edit_enabled, true) $$;
REVOKE EXECUTE ON FUNCTION workspace.sync_scheduling_enabled(bigint) FROM PUBLIC;
