-- Per-mailbox notification history, policy and channel preferences.
CREATE TABLE workspace.notification_types (
    source_app text NOT NULL,
    type_id text NOT NULL,
    default_inapp boolean NOT NULL DEFAULT true,
    mandatory_inapp boolean NOT NULL DEFAULT false,
    PRIMARY KEY (source_app, type_id),
    CHECK (NOT mandatory_inapp OR (source_app = 'core:security' AND type_id = 'security.alert'))
);

INSERT INTO workspace.notification_types (source_app, type_id) VALUES
    ('core:mail', 'mail.received'), ('core:calendar', 'calendar.invitation'),
    ('core:tasks', 'task.assigned'), ('core:tasks', 'task.due'),
    ('core:notes', 'note.comment'), ('core:security', 'security.alert');

CREATE TABLE workspace.notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    source_app text NOT NULL,
    type_id text NOT NULL,
    event_key text NOT NULL CHECK (length(event_key) BETWEEN 1 AND 256),
    title_key text NOT NULL CHECK (length(title_key) BETWEEN 1 AND 256),
    body_key text NOT NULL DEFAULT '',
    params jsonb NOT NULL DEFAULT '{}',
    link text NOT NULL DEFAULT '',
    inapp boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    read_at timestamptz,
    expires_at timestamptz,
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (source_app, type_id) REFERENCES workspace.notification_types(source_app, type_id),
    UNIQUE (tenant_id, mailbox_id, source_app, type_id, event_key)
);
CREATE INDEX workspace_notifications_feed ON workspace.notifications(tenant_id, mailbox_id, id DESC) WHERE inapp;

CREATE TABLE workspace.notification_preferences (
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    source_app text NOT NULL,
    type_id text NOT NULL,
    channel text NOT NULL CHECK (length(channel) BETWEEN 1 AND 128),
    enabled boolean NOT NULL,
    PRIMARY KEY (tenant_id, mailbox_id, source_app, type_id, channel),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES public.mailboxes(tenant_id, id) ON DELETE CASCADE,
    FOREIGN KEY (source_app, type_id) REFERENCES workspace.notification_types(source_app, type_id)
);

DO $$
DECLARE relation text;
BEGIN
    FOREACH relation IN ARRAY ARRAY['notifications', 'notification_preferences'] LOOP
        EXECUTE format('ALTER TABLE workspace.%I ENABLE ROW LEVEL SECURITY', relation);
        EXECUTE format('ALTER TABLE workspace.%I FORCE ROW LEVEL SECURITY', relation);
        EXECUTE format(
            'CREATE POLICY member_scope ON workspace.%I USING (
                tenant_id = nullif(current_setting(''urmail.tenant_id'', true), '''')::bigint
                AND mailbox_id = nullif(current_setting(''urmail.mailbox_id'', true), '''')::bigint
            )', relation);
    END LOOP;
END $$;

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app','urmail_platform','urmail_svc_workspace'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.notifications, workspace.notification_preferences TO %I', grantee);
            EXECUTE format('GRANT SELECT ON workspace.notification_types TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE workspace.notifications_id_seq TO %I', grantee);
        END IF;
    END LOOP;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='urmail_platform') THEN
        GRANT INSERT, UPDATE ON workspace.notification_types TO urmail_platform;
    END IF;
END $$;

-- A delivery is tied to the binding that existed when the event was created.
-- A new binding never inherits pending deliveries from an earlier binding.
CREATE TABLE workspace.notification_deliveries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    notification_id bigint NOT NULL REFERENCES workspace.notifications(id) ON DELETE CASCADE,
    channel text NOT NULL,
    binding_id bigint NOT NULL REFERENCES integration.plugin_account_links(id) ON DELETE CASCADE,
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sent','cancelled','failed')),
    UNIQUE (notification_id,channel,binding_id)
);
CREATE INDEX workspace_delivery_pending ON workspace.notification_deliveries(next_attempt_at,id) WHERE state='pending';

-- An upgrade following rollback reuses the archived rows and identity sequences.
DO $resume$
DECLARE row record;
BEGIN
  IF to_regnamespace('urmail_notifications_0214_rollback') IS NULL THEN RETURN; END IF;
  DROP TABLE workspace.notification_deliveries, workspace.notifications, workspace.notification_preferences, workspace.notification_types;
  ALTER TABLE urmail_notifications_0214_rollback.notification_types SET SCHEMA workspace;
  ALTER TABLE urmail_notifications_0214_rollback.notification_preferences SET SCHEMA workspace;
  ALTER TABLE urmail_notifications_0214_rollback.notifications SET SCHEMA workspace;
  ALTER TABLE urmail_notifications_0214_rollback.notification_deliveries SET SCHEMA workspace;
  INSERT INTO integration.outbox_events SELECT * FROM urmail_notifications_0214_rollback.outbox;
  DROP TABLE urmail_notifications_0214_rollback.outbox;
  DROP SCHEMA urmail_notifications_0214_rollback;
  -- Reapply current v4 choices below, respecting changes made while v4 ran.
  FOR row IN SELECT tenant_id,id FROM public.mailboxes LOOP
    PERFORM set_config('urmail.tenant_id',row.tenant_id::text,true),set_config('urmail.mailbox_id',row.id::text,true);
    UPDATE workspace.notification_preferences SET enabled=false WHERE tenant_id=row.tenant_id AND mailbox_id=row.id
      AND source_app='core:mail' AND type_id='mail.received' AND channel='plugin:telegram-bot/telegram' AND enabled;
  END LOOP;
END $resume$;

CREATE FUNCTION workspace.enqueue_notification_channels() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    INSERT INTO workspace.notification_deliveries(notification_id, channel, binding_id)
    SELECT NEW.id, p.channel, l.id
    FROM workspace.notification_preferences p
    JOIN integration.plugin_account_links l ON l.tenant_id=p.tenant_id AND l.mailbox_id=p.mailbox_id
        AND l.plugin_id=split_part(substr(p.channel,8),'/',1) AND l.revoked_at IS NULL
    WHERE p.tenant_id=NEW.tenant_id AND p.mailbox_id=NEW.mailbox_id
        AND p.source_app=NEW.source_app AND p.type_id=NEW.type_id AND p.enabled
        AND p.channel LIKE 'plugin:%/%';
    RETURN NEW;
END $$;
CREATE TRIGGER enqueue_notification_channels AFTER INSERT ON workspace.notifications
    FOR EACH ROW EXECUTE FUNCTION workspace.enqueue_notification_channels();

ALTER TABLE workspace.notification_deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace.notification_deliveries FORCE ROW LEVEL SECURITY;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='urmail_platform') THEN
        GRANT SELECT,INSERT,UPDATE,DELETE ON workspace.notification_deliveries TO urmail_platform;
        GRANT USAGE,SELECT ON SEQUENCE workspace.notification_deliveries_id_seq TO urmail_platform;
    END IF;
END $$;

-- Publish recipient changes in the same transaction as the collaboration write.
CREATE FUNCTION workspace.schedule_task_notification() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE recipient bigint := COALESCE(NEW.assignee_mailbox_id,NEW.creator_mailbox_id);
BEGIN
    IF NEW.assignee_mailbox_id IS NOT NULL AND (TG_OP='INSERT' OR NEW.assignee_mailbox_id IS DISTINCT FROM OLD.assignee_mailbox_id) THEN
        INSERT INTO integration.outbox_events(tenant_id,event_type,payload) VALUES(NEW.tenant_id,'workspace.notification.task_assigned',
            jsonb_build_object('mailbox_id',recipient,'resource_id',NEW.id));
    END IF;
    IF NEW.due_at IS NOT NULL AND NEW.status NOT IN ('done','archived') AND
        (TG_OP='INSERT' OR OLD.due_at IS DISTINCT FROM NEW.due_at OR OLD.assignee_mailbox_id IS DISTINCT FROM NEW.assignee_mailbox_id OR OLD.status IN ('done','archived')) THEN
        INSERT INTO integration.outbox_events(tenant_id,event_type,payload,next_attempt_at) VALUES(NEW.tenant_id,'workspace.notification.task_due',
            jsonb_build_object('mailbox_id',recipient,'resource_id',NEW.id,'due_at',NEW.due_at),NEW.due_at);
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER schedule_task_notification AFTER INSERT OR UPDATE OF assignee_mailbox_id,due_at,status ON workspace.tasks
    FOR EACH ROW EXECUTE FUNCTION workspace.schedule_task_notification();

CREATE FUNCTION workspace.schedule_comment_notification() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
    INSERT INTO integration.outbox_events(tenant_id,event_type,payload)
    SELECT n.tenant_id,'workspace.notification.note_comment',jsonb_build_object('mailbox_id',n.author_mailbox_id,'resource_id',n.id,'comment_id',NEW.id,'space_id',n.space_id)
    FROM workspace.notes n WHERE n.id=NEW.note_id AND n.author_mailbox_id<>NEW.author_mailbox_id;
    RETURN NEW;
END $$;
CREATE TRIGGER schedule_comment_notification AFTER INSERT ON workspace.note_comments
    FOR EACH ROW EXECUTE FUNCTION workspace.schedule_comment_notification();

-- An old binding alone is insufficient: v4 defaulted notify_enabled to true
-- during binding. Restore only an explicitly saved mailbox preference with
-- an existing eligible grant and at least one live, mail-authorized binding.
DO $$
DECLARE saved record; prefs jsonb; tenant bigint;
BEGIN
  FOR tenant IN SELECT id FROM public.tenants LOOP
    PERFORM set_config('urmail.tenant_id',tenant::text,true);
    FOR saved IN
        SELECT DISTINCT l.tenant_id,l.mailbox_id,kv.value
        FROM integration.plugin_account_links l
        JOIN public.mailboxes m ON m.tenant_id=l.tenant_id AND m.id=l.mailbox_id AND m.status='active'
        JOIN integration.mailbox_plugin_grants g ON (g.tenant_id,g.mailbox_id,g.plugin_id)=(l.tenant_id,l.mailbox_id,l.plugin_id)
        JOIN integration.plugin_kv kv ON kv.plugin_id=l.plugin_id AND kv.key='prefs:mailbox:' || l.mailbox_id::text
        WHERE l.tenant_id=tenant AND l.plugin_id='telegram-bot' AND l.revoked_at IS NULL AND g.revoked_at IS NULL AND g.added_to_workspace
            AND l.delegated_scopes @> ARRAY['mail:read'] AND g.granted_scopes @> ARRAY['mail:read']
            AND l.preferences->'notify_enabled' IS DISTINCT FROM 'false'::jsonb
            AND (kv.expires_at IS NULL OR kv.expires_at>now())
    LOOP
        BEGIN
            prefs:=convert_from(saved.value,'UTF8')::jsonb;
        EXCEPTION WHEN data_exception THEN
            CONTINUE;
        END;
        IF prefs->'notify_new_mail'='true'::jsonb THEN
            PERFORM set_config('urmail.tenant_id',saved.tenant_id::text,true),set_config('urmail.mailbox_id',saved.mailbox_id::text,true);
            INSERT INTO workspace.notification_preferences(tenant_id,mailbox_id,source_app,type_id,channel,enabled)
            VALUES(saved.tenant_id,saved.mailbox_id,'core:mail','mail.received','plugin:telegram-bot/telegram',true) ON CONFLICT(tenant_id,mailbox_id,source_app,type_id,channel) DO UPDATE SET enabled=true;
        END IF;
    END LOOP;
  END LOOP;
END $$;
