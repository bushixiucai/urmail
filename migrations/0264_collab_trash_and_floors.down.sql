DROP TABLE IF EXISTS public.mailbox_sync_floors;

DROP TRIGGER IF EXISTS mailbox_contacts_trash_upd ON public.mailbox_contacts;
DROP TRIGGER IF EXISTS mailbox_contacts_trash_ins ON public.mailbox_contacts;
DROP TRIGGER IF EXISTS mailbox_events_trash_upd ON public.mailbox_events;
DROP TRIGGER IF EXISTS mailbox_events_trash_ins ON public.mailbox_events;
DROP FUNCTION IF EXISTS workspace.trash_stamp();

DROP INDEX IF EXISTS public.mailbox_contacts_purge;
DROP INDEX IF EXISTS public.mailbox_events_purge;
ALTER TABLE public.mailbox_contacts
    DROP COLUMN IF EXISTS purge_after,
    DROP COLUMN IF EXISTS trashed_by;
ALTER TABLE public.mailbox_events
    DROP COLUMN IF EXISTS purge_after,
    DROP COLUMN IF EXISTS trash_prev_status,
    DROP COLUMN IF EXISTS trashed_by;
