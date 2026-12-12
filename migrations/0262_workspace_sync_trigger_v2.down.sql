-- 逐字节还原 0216 的 workspace.require_dav_source_writer() 定义（pg_get_functiondef 与 0216 一致）。
-- 四张表上的 dav_sources_readonly 触发器未被 0262 改动，因此无需重建。
CREATE OR REPLACE FUNCTION workspace.require_dav_source_writer() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, workspace
AS $$
DECLARE
    old_source bigint;
    new_source bigint;
    writer bigint := nullif(current_setting('urmail.dav_source_id', true), '')::bigint;
    source_kind text := CASE WHEN TG_TABLE_NAME IN ('mailbox_calendars','mailbox_events') THEN 'calendar' ELSE 'contacts' END;
    old_collection bigint;
    new_collection bigint;
BEGIN
    IF TG_TABLE_NAME IN ('mailbox_addressbooks', 'mailbox_calendars') THEN
        IF TG_OP <> 'INSERT' THEN old_collection := OLD.id; END IF;
        IF TG_OP <> 'DELETE' THEN new_collection := NEW.id; END IF;
    ELSIF TG_TABLE_NAME = 'mailbox_contacts' THEN
        IF TG_OP <> 'INSERT' THEN old_collection := OLD.addressbook_id; END IF;
        IF TG_OP <> 'DELETE' THEN new_collection := NEW.addressbook_id; END IF;
    ELSE
        IF TG_OP <> 'INSERT' THEN old_collection := OLD.calendar_id; END IF;
        IF TG_OP <> 'DELETE' THEN new_collection := NEW.calendar_id; END IF;
    END IF;
    IF old_collection IS NOT NULL THEN
        SELECT id INTO old_source FROM workspace.dav_sources WHERE kind=source_kind AND collection_id=old_collection;
    END IF;
    IF new_collection IS NOT NULL THEN
        SELECT id INTO new_source FROM workspace.dav_sources WHERE kind=source_kind AND collection_id=new_collection;
    END IF;
    IF (old_source IS NOT NULL AND writer IS DISTINCT FROM old_source)
        OR (new_source IS NOT NULL AND writer IS DISTINCT FROM new_source) THEN
        RAISE EXCEPTION 'external DAV collections are read-only'
            USING ERRCODE = '42501', CONSTRAINT = 'dav_sources_readonly';
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END
$$;
