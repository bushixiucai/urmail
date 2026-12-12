-- 回到按 (租户, 应用, request_id) 唯一：跨邮箱重复的 request_id 只保留最早的一条
-- （幂等记录是 24 小时有效的临时账本，不含业务数据，丢弃多余记录不影响已写入的资源）。
-- 表强制行级安全，因此按租户逐个设置事务级租户上下文后再清理。
DO $dedupe$
DECLARE tenant bigint;
BEGIN
  FOR tenant IN SELECT id FROM public.tenants LOOP
    PERFORM set_config('urmail.tenant_id', tenant::text, true);
    DELETE FROM workspace.plugin_api_idempotency a
     USING workspace.plugin_api_idempotency b
     WHERE a.tenant_id = tenant AND b.tenant_id = tenant
       AND a.plugin_id = b.plugin_id AND a.request_id = b.request_id
       AND (a.created_at, a.principal_mailbox_id) > (b.created_at, b.principal_mailbox_id);
  END LOOP;
END $dedupe$;
ALTER TABLE workspace.plugin_api_idempotency
    DROP CONSTRAINT plugin_api_idempotency_pkey;
ALTER TABLE workspace.plugin_api_idempotency
    ADD CONSTRAINT plugin_api_idempotency_pkey
    PRIMARY KEY (tenant_id, plugin_id, request_id);
