-- 还原 0261 的占位版本（回落默认值），然后删除策略表。
CREATE OR REPLACE FUNCTION workspace.sync_delete_grace(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT 600 $$;

CREATE OR REPLACE FUNCTION workspace.sync_notify_grace(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT 120 $$;

CREATE OR REPLACE FUNCTION workspace.sync_max_pending(p_tenant_id bigint) RETURNS integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$ SELECT 5000 $$;

DROP FUNCTION IF EXISTS workspace.sync_scheduling_enabled(bigint);
DROP FUNCTION IF EXISTS public.urmail_workspace_sync_policy(bigint);
DROP TABLE IF EXISTS workspace.sync_policy;
