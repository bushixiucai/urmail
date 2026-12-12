-- 回退保护：出站队列非空意味着存在尚未推送 / 待确认的本地变更，回退会静默丢弃它们。
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workspace.sync_outbox) THEN
        RAISE EXCEPTION 'cannot roll back 0261: workspace.sync_outbox is not empty; run "urmailctl sync disable-writable" (drain or export the queue) first'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TRIGGER IF EXISTS sync_capture_contacts_upd ON public.mailbox_contacts;
DROP TRIGGER IF EXISTS sync_capture_contacts_ins ON public.mailbox_contacts;
DROP TRIGGER IF EXISTS sync_capture_events_upd ON public.mailbox_events;
DROP TRIGGER IF EXISTS sync_capture_events_ins ON public.mailbox_events;
DROP FUNCTION IF EXISTS workspace.sync_capture();
DROP FUNCTION IF EXISTS workspace.sync_max_pending(bigint);
DROP FUNCTION IF EXISTS workspace.sync_notify_grace(bigint);
DROP FUNCTION IF EXISTS workspace.sync_delete_grace(bigint);
DROP TABLE IF EXISTS workspace.sync_outbox;
