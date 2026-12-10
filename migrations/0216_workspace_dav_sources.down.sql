DROP TRIGGER dav_sources_readonly ON public.mailbox_events;
DROP TRIGGER dav_sources_readonly ON public.mailbox_contacts;
DROP TRIGGER dav_sources_readonly ON public.mailbox_calendars;
DROP TRIGGER dav_sources_readonly ON public.mailbox_addressbooks;
DROP FUNCTION workspace.require_dav_source_writer();

-- Keep ownership and the encrypted connection details for a future upgrade.
-- The old server reads only native rows and the deletion changes below.
CREATE TABLE IF NOT EXISTS workspace.dav_sources_rollback (
    id bigint PRIMARY KEY,
    snapshot jsonb NOT NULL
);
REVOKE ALL ON workspace.dav_sources_rollback FROM PUBLIC;
INSERT INTO workspace.dav_sources_rollback(id,snapshot)
SELECT id,to_jsonb(s) FROM workspace.dav_sources s
ON CONFLICT (id) DO UPDATE SET snapshot=EXCLUDED.snapshot;

-- Preserve client-visible removal when a v4 server resumes serving native data.
WITH removed AS (
    UPDATE public.mailbox_events e SET deleted_at=now(), updated_at=now(), version=e.version+1
    FROM workspace.dav_sources c WHERE c.kind='calendar' AND c.collection_id=e.calendar_id AND e.deleted_at IS NULL
    RETURNING e.tenant_id,e.mailbox_id,e.id,e.version
) INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
  SELECT tenant_id,mailbox_id,'event',id,version,true FROM removed;
WITH removed AS (
    UPDATE public.mailbox_contacts e SET deleted_at=now(), updated_at=now(), version=e.version+1
    FROM workspace.dav_sources c WHERE c.kind='contacts' AND c.collection_id=e.addressbook_id AND e.deleted_at IS NULL
    RETURNING e.tenant_id,e.mailbox_id,e.id,e.version
) INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
  SELECT tenant_id,mailbox_id,'contact',id,version,true FROM removed;
WITH removed AS (
    UPDATE public.mailbox_calendars SET deleted_at=now(), updated_at=now(), version=version+1
     WHERE id IN (SELECT collection_id FROM workspace.dav_sources WHERE kind='calendar') AND deleted_at IS NULL
     RETURNING tenant_id,mailbox_id,id,version
) INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
  SELECT tenant_id,mailbox_id,'calendar',id,version,true FROM removed;
WITH removed AS (
    UPDATE public.mailbox_addressbooks SET deleted_at=now(), updated_at=now(), version=version+1
     WHERE id IN (SELECT collection_id FROM workspace.dav_sources WHERE kind='contacts') AND deleted_at IS NULL
     RETURNING tenant_id,mailbox_id,id,version
) INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted)
  SELECT tenant_id,mailbox_id,'addressbook',id,version,true FROM removed;

DROP TABLE workspace.dav_source_items;
DROP TABLE workspace.dav_sources;
