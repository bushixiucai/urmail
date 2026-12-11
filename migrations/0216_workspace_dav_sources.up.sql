CREATE TABLE workspace.dav_sources (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    kind text NOT NULL CHECK (kind IN ('calendar', 'contacts')),
    name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 200),
    endpoint text NOT NULL CHECK (length(endpoint) BETWEEN 1 AND 2048),
    credentials text NOT NULL,
    collection_id bigint,
    generation bigint NOT NULL DEFAULT 1,
    last_synced_at timestamptz,
    next_sync_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE,
    UNIQUE (tenant_id, mailbox_id, id)
);

CREATE UNIQUE INDEX dav_sources_active_endpoint
    ON workspace.dav_sources (tenant_id, mailbox_id, kind, endpoint)
    WHERE revoked_at IS NULL;

CREATE INDEX dav_sources_due ON workspace.dav_sources (next_sync_at)
    WHERE revoked_at IS NULL;
CREATE UNIQUE INDEX dav_sources_collection
    ON workspace.dav_sources (kind, collection_id) WHERE collection_id IS NOT NULL;

CREATE TABLE workspace.dav_source_items (
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    source_id bigint NOT NULL,
    upstream_path text NOT NULL,
    content_digest text NOT NULL,
    resource_id bigint NOT NULL,
    PRIMARY KEY (source_id, upstream_path),
    FOREIGN KEY (tenant_id, mailbox_id, source_id)
        REFERENCES workspace.dav_sources(tenant_id, mailbox_id, id) ON DELETE CASCADE
);

CREATE FUNCTION workspace.require_dav_source_writer() RETURNS trigger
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

REVOKE EXECUTE ON FUNCTION workspace.require_dav_source_writer() FROM PUBLIC;

CREATE TRIGGER dav_sources_readonly BEFORE INSERT OR UPDATE OR DELETE ON public.mailbox_calendars
    FOR EACH ROW EXECUTE FUNCTION workspace.require_dav_source_writer();
CREATE TRIGGER dav_sources_readonly BEFORE INSERT OR UPDATE OR DELETE ON public.mailbox_events
    FOR EACH ROW EXECUTE FUNCTION workspace.require_dav_source_writer();
CREATE TRIGGER dav_sources_readonly BEFORE INSERT OR UPDATE OR DELETE ON public.mailbox_addressbooks
    FOR EACH ROW EXECUTE FUNCTION workspace.require_dav_source_writer();
CREATE TRIGGER dav_sources_readonly BEFORE INSERT OR UPDATE OR DELETE ON public.mailbox_contacts
    FOR EACH ROW EXECUTE FUNCTION workspace.require_dav_source_writer();

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['dav_sources','dav_source_items'] LOOP
        EXECUTE format('ALTER TABLE workspace.%I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY dav_source_owner ON workspace.%I USING (
            tenant_id = nullif(current_setting(''urmail.tenant_id'', true), '''')::bigint AND
            mailbox_id = nullif(current_setting(''urmail.mailbox_id'', true), '''')::bigint)', t);
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.%I TO urmail_platform', t);
        END IF;
    END LOOP;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT USAGE, SELECT ON SEQUENCE workspace.dav_sources_id_seq TO urmail_platform;
    END IF;
END $$;

DO $$
DECLARE
    saved workspace.dav_sources%ROWTYPE;
    new_collection bigint;
    restored_name text;
BEGIN
    IF to_regclass('workspace.dav_sources_rollback') IS NULL THEN
        RETURN;
    END IF;

    FOR saved IN
        SELECT source.* FROM workspace.dav_sources_rollback archived
        CROSS JOIN LATERAL jsonb_populate_record(NULL::workspace.dav_sources, archived.snapshot) AS source
        JOIN public.mailboxes mailbox ON mailbox.tenant_id=source.tenant_id AND mailbox.id=source.mailbox_id
        ORDER BY source.id
    LOOP
        new_collection := NULL;
        restored_name := saved.name;
        IF saved.revoked_at IS NULL AND saved.kind = 'calendar' THEN
            IF EXISTS (SELECT 1 FROM public.mailbox_calendars
                        WHERE tenant_id=saved.tenant_id AND mailbox_id=saved.mailbox_id
                          AND lower(name)=lower(saved.name) AND deleted_at IS NULL) THEN
                restored_name := left(saved.name, 170) || ' (DAV ' || saved.id || ')';
            END IF;
            INSERT INTO public.mailbox_calendars(tenant_id,mailbox_id,name)
                VALUES(saved.tenant_id,saved.mailbox_id,restored_name) RETURNING id INTO new_collection;
            INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version)
                SELECT tenant_id,mailbox_id,'calendar',id,version FROM public.mailbox_calendars WHERE id=new_collection;
        ELSIF saved.revoked_at IS NULL THEN
            IF EXISTS (SELECT 1 FROM public.mailbox_addressbooks
                        WHERE tenant_id=saved.tenant_id AND mailbox_id=saved.mailbox_id
                          AND lower(name)=lower(saved.name) AND deleted_at IS NULL) THEN
                restored_name := left(saved.name, 170) || ' (DAV ' || saved.id || ')';
            END IF;
            INSERT INTO public.mailbox_addressbooks(tenant_id,mailbox_id,name)
                VALUES(saved.tenant_id,saved.mailbox_id,restored_name) RETURNING id INTO new_collection;
            INSERT INTO public.mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version)
                SELECT tenant_id,mailbox_id,'addressbook',id,version FROM public.mailbox_addressbooks WHERE id=new_collection;
        END IF;
        INSERT INTO workspace.dav_sources(id,tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,generation,revoked_at)
            OVERRIDING SYSTEM VALUE VALUES(saved.id,saved.tenant_id,saved.mailbox_id,saved.kind,restored_name,
                saved.endpoint,saved.credentials,new_collection,saved.generation+1,saved.revoked_at);
    END LOOP;
    PERFORM setval('workspace.dav_sources_id_seq', greatest(1, max(id)), count(*) > 0) FROM workspace.dav_sources;
    DROP TABLE workspace.dav_sources_rollback;
END $$;
