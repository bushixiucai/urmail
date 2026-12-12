-- 回退保护：存在可写链路且令牌 / 外发账本非空时拒绝回退（保全外发审计与限流依据）。
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workspace.dav_sources WHERE direction <> 'pull')
       AND (EXISTS (SELECT 1 FROM workspace.sync_confirmations) OR EXISTS (SELECT 1 FROM workspace.sync_notify_ledger)) THEN
        RAISE EXCEPTION 'cannot roll back 0268: scheduling confirmations / notify ledger are not empty on writable sources; run "urmailctl sync disable-writable" first'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TRIGGER IF EXISTS sync_sched_guard ON public.mailbox_events;
DROP FUNCTION IF EXISTS workspace.sync_sched_guard();
DROP FUNCTION IF EXISTS workspace.sync_event_class(text, jsonb, text[]);
DROP FUNCTION IF EXISTS workspace.sync_event_has_participants(text, jsonb, text[]);
DROP FUNCTION IF EXISTS workspace.sync_attendee_emails(jsonb);
DROP FUNCTION IF EXISTS workspace.sync_norm_addr(text);

DROP TABLE IF EXISTS workspace.event_local_notes;
DROP TABLE IF EXISTS workspace.sync_notify_ledger;
DROP TABLE IF EXISTS workspace.sync_confirmations;

ALTER TABLE workspace.dav_sources
    DROP COLUMN IF EXISTS sched_evidence_misses,
    DROP COLUMN IF EXISTS sched_unverified,
    DROP COLUMN IF EXISTS sched_lock;
ALTER TABLE workspace.dav_source_items
    DROP COLUMN IF EXISTS attendee_count,
    DROP COLUMN IF EXISTS lock_reason,
    DROP COLUMN IF EXISTS sched_class;
