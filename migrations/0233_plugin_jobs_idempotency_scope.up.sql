-- M1-E 渗透测试修复：任务幂等键必须按邮箱隔离。
-- 原唯一索引是 (plugin_id, idempotency_key)：同一应用里邮箱 B 以邮箱 A 用过的键入队时，
-- 会被静默折叠为 A 的任务并读到 A 任务的状态 / 错误信息（跨成员信息泄露 + B 的任务丢失）。
-- 现改为 (plugin_id, 邮箱, key)：应用级任务（mailbox_id 为 NULL）单独成组。
DROP INDEX IF EXISTS integration.plugin_jobs_idempotency;
CREATE UNIQUE INDEX plugin_jobs_idempotency ON integration.plugin_jobs (plugin_id, (COALESCE(mailbox_id, 0)), idempotency_key)
    WHERE idempotency_key IS NOT NULL;
