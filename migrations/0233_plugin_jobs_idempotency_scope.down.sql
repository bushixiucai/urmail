-- 回到按应用全局唯一：跨邮箱重复的键只保留最早的一条，其余清空幂等键（任务本身保留）。
UPDATE integration.plugin_jobs j SET idempotency_key = NULL
 WHERE idempotency_key IS NOT NULL
   AND EXISTS (SELECT 1 FROM integration.plugin_jobs o
                WHERE o.plugin_id = j.plugin_id AND o.idempotency_key = j.idempotency_key AND o.id < j.id);
DROP INDEX IF EXISTS integration.plugin_jobs_idempotency;
CREATE UNIQUE INDEX plugin_jobs_idempotency ON integration.plugin_jobs (plugin_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
