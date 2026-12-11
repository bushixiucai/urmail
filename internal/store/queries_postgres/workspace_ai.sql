-- name: AIGetDefault :one
-- sqllint:ignore-tenant
-- The platform manages the default provider per task type for all mailboxes.
SELECT app_id FROM workspace.ai_task_defaults WHERE task_type=$1;

-- name: AISetDefault :exec
-- sqllint:ignore-tenant
INSERT INTO workspace.ai_task_defaults (task_type,app_id) VALUES ($1,$2)
ON CONFLICT (task_type) DO UPDATE SET app_id=EXCLUDED.app_id;

-- name: AIClearDefault :exec
-- sqllint:ignore-tenant
DELETE FROM workspace.ai_task_defaults WHERE task_type=$1;

-- name: AISetBudget :exec
INSERT INTO workspace.ai_budget_policies (tenant_id,mailbox_id,calls,tokens,cost_micros,initialized)
VALUES ($1,$2,sqlc.arg(call_limit)::bigint,sqlc.arg(token_limit)::bigint,sqlc.arg(cost_limit)::bigint,true)
ON CONFLICT (tenant_id,mailbox_id) DO UPDATE SET calls=EXCLUDED.calls,tokens=EXCLUDED.tokens,cost_micros=EXCLUDED.cost_micros,initialized=true,import_app_id=NULL;

-- name: AIPendingBudgetImports :many
-- sqllint:ignore-tenant
-- The platform upgrade imports each pre-existing site's limits once.
SELECT tenant_id,coalesce(import_app_id,'')::text AS source_app
FROM workspace.ai_budget_policies WHERE mailbox_id=0 AND NOT initialized AND import_app_id IS NOT NULL;

-- name: AIImportLegacyBudget :exec
UPDATE workspace.ai_budget_policies
SET calls=sqlc.arg(call_limit)::bigint,tokens=sqlc.arg(token_limit)::bigint,initialized=true,import_app_id=NULL
WHERE tenant_id=$1 AND mailbox_id=0 AND NOT initialized AND import_app_id=sqlc.arg(source_app)::text;

-- name: AIEffectiveBudget :one
SELECT coalesce(calls,0)::bigint AS calls,coalesce(tokens,0)::bigint AS tokens,coalesce(cost_micros,0)::bigint AS cost_micros,initialized
FROM workspace.ai_budget_policies WHERE tenant_id=$1 AND mailbox_id IN (0,sqlc.arg(mailbox_id)::bigint)
ORDER BY mailbox_id DESC LIMIT 1 FOR SHARE;

-- name: AIGetConsent :one
SELECT EXISTS(SELECT 1 FROM workspace.ai_cloud_consents WHERE tenant_id=$1 AND mailbox_id=$2 AND app_id=$3 AND granted) AS granted;

-- name: AISetConsent :exec
INSERT INTO workspace.ai_cloud_consents (tenant_id,mailbox_id,app_id,granted) VALUES ($1,$2,$3,$4)
ON CONFLICT (tenant_id,mailbox_id,app_id) DO UPDATE SET granted=EXCLUDED.granted,updated_at=now();

-- name: AILockMailbox :exec
SELECT pg_advisory_xact_lock(hashtextextended(
 'workspace.ai.mailbox:'||sqlc.arg(tenant_id)::bigint::text||':'||sqlc.arg(mailbox_id)::bigint::text,0));

-- name: AIEnsureUsage :exec
INSERT INTO workspace.ai_daily_usage (tenant_id,mailbox_id,usage_day,payer)
VALUES ($1,$2,(now() AT TIME ZONE 'UTC')::date,$3) ON CONFLICT DO NOTHING;

-- name: AIHoldUsage :one
UPDATE workspace.ai_daily_usage SET held_calls=held_calls+1,
 held_tokens=held_tokens+sqlc.arg(tokens_to_hold)::bigint,
 held_cost_micros=held_cost_micros+sqlc.arg(cost_to_hold)::bigint
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id) AND payer=sqlc.arg(payer)
 AND usage_day=(now() AT TIME ZONE 'UTC')::date
 AND (sqlc.arg(call_limit)::bigint=0 OR calls+held_calls+1<=sqlc.arg(call_limit))
 AND (sqlc.arg(token_limit)::bigint=0 OR tokens+held_tokens+sqlc.arg(tokens_to_hold)<=sqlc.arg(token_limit))
 AND (sqlc.arg(cost_limit)::bigint=0 OR cost_micros+held_cost_micros+sqlc.arg(cost_to_hold)<=sqlc.arg(cost_limit))
RETURNING usage_day;

-- name: AISettleUsage :execrows
UPDATE workspace.ai_daily_usage SET held_calls=held_calls-1,
 held_tokens=held_tokens-sqlc.arg(release_tokens)::bigint,
 held_cost_micros=held_cost_micros-sqlc.arg(release_cost)::bigint,
 calls=calls+sqlc.arg(used_calls)::bigint,
 tokens=tokens+sqlc.arg(used_tokens)::bigint,cost_micros=cost_micros+sqlc.arg(used_cost)::bigint
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id) AND usage_day=sqlc.arg(usage_day) AND payer=sqlc.arg(payer);

-- name: AIDailyUsage :many
SELECT * FROM workspace.ai_daily_usage WHERE tenant_id=$1 AND mailbox_id=$2 AND usage_day=(now() AT TIME ZONE 'UTC')::date ORDER BY payer;

-- name: AIEnsureMessage :exec
INSERT INTO workspace.ai_summary_messages (tenant_id,mailbox_id,message_key,source_folder,source_uid,source_validity) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING;

-- name: AIGetMessage :one
SELECT * FROM workspace.ai_summary_messages WHERE tenant_id=$1 AND mailbox_id=$2 AND message_key=$3;

-- name: AIChangeMessage :one
UPDATE workspace.ai_summary_messages SET default_operation=$4,suppressed=$5,purged=$6,generation=generation+1
WHERE tenant_id=$1 AND mailbox_id=$2 AND message_key=$3 RETURNING *;

-- name: AIInsertOperation :one
INSERT INTO workspace.ai_operations (tenant_id,mailbox_id,operation_id,request_hash,task_type,app_id,config_revision,locality,payer,usage_day,held_tokens,held_cost_micros,status,message_key,generation,result_kind)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'reserved',$13,$14,$15)
RETURNING *;

-- name: AIGetOperation :one
SELECT * FROM workspace.ai_operations WHERE tenant_id=$1 AND mailbox_id=$2 AND operation_id=$3;

-- name: AIDispatch :execrows
UPDATE workspace.ai_operations SET dispatched=true,updated_at=floor(extract(epoch FROM now()))::bigint
WHERE tenant_id=$1 AND mailbox_id=$2 AND operation_id=$3 AND status='reserved' AND NOT dispatched;

-- name: AIFinishOperation :execrows
UPDATE workspace.ai_operations SET status=$4,actual_tokens=$5,actual_cost_micros=$6,updated_at=floor(extract(epoch FROM now()))::bigint
WHERE tenant_id=$1 AND mailbox_id=$2 AND operation_id=$3 AND status IN ('reserved','uncertain');

-- name: AIStoreResult :exec
INSERT INTO workspace.ai_task_results (tenant_id,mailbox_id,operation_id,result) VALUES ($1,$2,$3,$4);

-- name: AIGetResult :one
SELECT result FROM workspace.ai_task_results WHERE tenant_id=$1 AND mailbox_id=$2 AND operation_id=$3;

-- name: AIListSummaries :many
SELECT o.operation_id,r.result,(m.default_operation=o.operation_id)::boolean AS is_default,o.created_at
FROM workspace.ai_operations o JOIN workspace.ai_task_results r USING (tenant_id,mailbox_id,operation_id)
JOIN workspace.ai_summary_messages m USING (tenant_id,mailbox_id,message_key)
WHERE o.tenant_id=$1 AND o.mailbox_id=$2 AND o.message_key=$3 AND o.task_type='summary@1' AND NOT m.purged
ORDER BY o.created_at,o.operation_id;

-- name: AIDeleteSummary :execrows
DELETE FROM workspace.ai_task_results r USING workspace.ai_operations o
WHERE r.tenant_id=o.tenant_id AND r.mailbox_id=o.mailbox_id AND r.operation_id=o.operation_id
 AND o.tenant_id=$1 AND o.mailbox_id=$2 AND o.message_key=$3 AND o.operation_id=$4 AND o.task_type='summary@1';

-- name: AIDeleteMessageResults :exec
DELETE FROM workspace.ai_task_results r USING workspace.ai_operations o
WHERE r.tenant_id=o.tenant_id AND r.mailbox_id=o.mailbox_id AND r.operation_id=o.operation_id
 AND o.tenant_id=$1 AND o.mailbox_id=$2 AND o.message_key=$3;

-- name: AIListAudit :many
SELECT operation_id,task_type,app_id,locality,payer,status,actual_tokens,actual_cost_micros,created_at,updated_at
FROM workspace.ai_operations WHERE tenant_id=$1 AND mailbox_id=$2
ORDER BY created_at DESC,operation_id LIMIT sqlc.arg(max_rows)::int;

-- name: AILatestRisk :one
SELECT r.result,o.updated_at FROM workspace.ai_operations o
JOIN workspace.ai_task_results r USING (tenant_id,mailbox_id,operation_id)
WHERE o.tenant_id=$1 AND o.mailbox_id=$2 AND o.message_key=$3 AND o.task_type='risk@1'
ORDER BY o.updated_at DESC,o.operation_id DESC LIMIT 1;

-- name: AIImportedRisk :one
SELECT result,floor(extract(epoch FROM updated_at))::bigint AS updated_at
FROM workspace.ai_imported_risk WHERE tenant_id=$1 AND mailbox_id=$2
 AND folder_hash=left(encode(sha256(convert_to(sqlc.arg(folder)::text,'UTF8')),'hex'),24)
 AND source_validity=$3 AND source_uid=$4 AND (expires_at IS NULL OR expires_at>now());

-- name: AIDeleteImportedRisk :exec
DELETE FROM workspace.ai_imported_risk WHERE tenant_id=$1 AND mailbox_id=$2
 AND folder_hash=left(encode(sha256(convert_to(sqlc.arg(folder)::text,'UTF8')),'hex'),24)
 AND source_validity=$3 AND source_uid=$4;

-- name: AIDueForRecovery :many
-- sqllint:ignore-tenant
SELECT tenant_id,mailbox_id,operation_id FROM workspace.ai_operations
WHERE status IN ('reserved','uncertain') AND updated_at < floor(extract(epoch FROM now()))::bigint - 120
ORDER BY updated_at,operation_id LIMIT 32;

-- name: AIClaimNativeChecks :many
WITH due AS (
    SELECT m.tenant_id,m.mailbox_id,m.message_key FROM workspace.ai_summary_messages m
    WHERE m.tenant_id=$1 AND m.mailbox_id=$2 AND NOT m.purged AND m.source_uid<>''
        AND m.verify_after <= floor(extract(epoch FROM now()))::bigint
        AND EXISTS(SELECT 1 FROM workspace.ai_operations o WHERE o.tenant_id=m.tenant_id AND o.mailbox_id=m.mailbox_id AND o.message_key=m.message_key)
    ORDER BY m.verify_after,m.message_key LIMIT 8 FOR UPDATE OF m SKIP LOCKED
)
UPDATE workspace.ai_summary_messages m SET verify_after=floor(extract(epoch FROM now()))::bigint+600
FROM due WHERE m.tenant_id=due.tenant_id AND m.mailbox_id=due.mailbox_id AND m.message_key=due.message_key
RETURNING m.source_folder,m.source_uid,m.source_validity;
