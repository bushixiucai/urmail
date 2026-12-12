-- M1-E 渗透测试后续修复：工作台数据 API 的幂等键必须按调用主体邮箱隔离。
-- 原主键是 (tenant_id, plugin_id, request_id)：同一应用里邮箱 B 复用邮箱 A 用过的 request_id
-- （使用确定性 ID 的应用很常见）会得到「请求 ID 被复用」，导致无法跨邮箱写入。
-- 现改为 (tenant_id, plugin_id, principal_mailbox_id, request_id)：
-- principal_mailbox_id 为调用主体邮箱；应用级 / 服务主体（无邮箱）固定为哨兵值 0，单独成组。
-- 原主键更窄，既有记录必然满足新主键，无需数据修复；记录本身仅保留 24 小时。
ALTER TABLE workspace.plugin_api_idempotency
    DROP CONSTRAINT plugin_api_idempotency_pkey;
ALTER TABLE workspace.plugin_api_idempotency
    ADD CONSTRAINT plugin_api_idempotency_pkey
    PRIMARY KEY (tenant_id, plugin_id, principal_mailbox_id, request_id);
