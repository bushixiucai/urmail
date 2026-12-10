CREATE SCHEMA urmail_notifications_0214_rollback;
REVOKE ALL ON SCHEMA urmail_notifications_0214_rollback FROM PUBLIC;
-- Keep private core events away from a v4 relay, preserving IDs and due times.
CREATE TABLE urmail_notifications_0214_rollback.outbox AS
    SELECT * FROM integration.outbox_events WHERE event_type LIKE 'workspace.notification.%';
DELETE FROM integration.outbox_events WHERE event_type LIKE 'workspace.notification.%';

-- v4 defaults notify_new_mail to true. Project the latest effective choice
-- for every Telegram binding. Preserve all other JSON preference properties.
DO $project$
DECLARE tenant bigint; member record; prefs jsonb; enabled boolean; raw bytea;
BEGIN
  FOR tenant IN SELECT id FROM public.tenants LOOP
    PERFORM set_config('urmail.tenant_id',tenant::text,true);
    FOR member IN SELECT DISTINCT l.mailbox_id,m.domain_id FROM integration.plugin_account_links l
      JOIN public.mailboxes m ON m.id=l.mailbox_id AND m.tenant_id=l.tenant_id
      WHERE l.tenant_id=tenant AND l.plugin_id='telegram-bot'
    LOOP
      PERFORM set_config('urmail.mailbox_id',member.mailbox_id::text,true);
      SELECT EXISTS(SELECT 1 FROM workspace.notification_preferences n
        JOIN integration.mailbox_plugin_grants g ON g.tenant_id=n.tenant_id AND g.mailbox_id=n.mailbox_id AND g.plugin_id='telegram-bot'
        JOIN integration.plugin_account_links l ON l.tenant_id=g.tenant_id AND l.mailbox_id=g.mailbox_id AND l.plugin_id=g.plugin_id
        JOIN integration.plugins p ON p.id=g.plugin_id
        JOIN integration.app_access_policies a ON a.app_kind='plugin' AND a.app_id=p.id
        WHERE n.tenant_id=tenant AND n.mailbox_id=member.mailbox_id AND n.source_app='core:mail' AND n.type_id='mail.received'
          AND n.channel='plugin:telegram-bot/telegram' AND n.enabled AND g.revoked_at IS NULL AND g.added_to_workspace
          AND l.revoked_at IS NULL AND l.delegated_scopes @> ARRAY['mail:read'] AND g.granted_scopes @> ARRAY['mail:read']
          AND l.preferences->'notify_enabled' IS DISTINCT FROM 'false'::jsonb
          AND NOT a.deny_all AND cardinality(a.denied_domain_ids)+cardinality(a.denied_department_ids)+cardinality(a.denied_group_ids)=0
          AND (p.domain_scope='all' OR EXISTS(SELECT 1 FROM integration.plugin_domain_scopes ds WHERE ds.plugin_id=p.id AND ds.domain_id=member.domain_id))
          AND (a.visibility_mode='all' OR
            (a.visibility_mode IN ('domains','custom') AND member.domain_id=ANY(a.domain_ids)) OR
            (a.visibility_mode IN ('departments','custom') AND EXISTS(SELECT 1 FROM identity.department_members dm WHERE dm.mailbox_id=member.mailbox_id AND dm.department_id=ANY(a.department_ids))) OR
            (a.visibility_mode IN ('groups','custom') AND EXISTS(SELECT 1 FROM identity.group_members gm WHERE gm.mailbox_id=member.mailbox_id AND gm.group_id=ANY(a.group_ids)))))
        INTO enabled;
      SELECT value INTO raw FROM integration.plugin_kv WHERE plugin_id='telegram-bot' AND key='prefs:mailbox:'||member.mailbox_id;
      BEGIN
        prefs:=COALESCE(convert_from(raw,'UTF8')::jsonb,'{}'::jsonb);
        IF jsonb_typeof(prefs)<>'object' THEN RAISE data_exception; END IF;
      EXCEPTION WHEN data_exception THEN
        -- Preserve malformed opaque bytes. The old host checks this per-link
        -- delivery switch independently of its fallback mailbox preference.
        UPDATE integration.plugin_account_links SET preferences=jsonb_set(preferences,'{notify_enabled}','false')
            WHERE tenant_id=tenant AND mailbox_id=member.mailbox_id AND plugin_id='telegram-bot' AND revoked_at IS NULL;
        CONTINUE;
      END;
      INSERT INTO integration.plugin_kv(plugin_id,key,value,updated_at) VALUES('telegram-bot','prefs:mailbox:'||member.mailbox_id,
        convert_to(jsonb_set(prefs,'{notify_new_mail}',to_jsonb(enabled))::text,'UTF8'),now())
        ON CONFLICT(plugin_id,key) DO UPDATE SET value=EXCLUDED.value,updated_at=EXCLUDED.updated_at,expires_at=NULL;
    END LOOP;
  END LOOP;
END $project$;
DROP TRIGGER IF EXISTS schedule_task_notification ON workspace.tasks;
DROP TRIGGER IF EXISTS schedule_comment_notification ON workspace.note_comments;
DROP FUNCTION IF EXISTS workspace.schedule_task_notification();
DROP FUNCTION IF EXISTS workspace.schedule_comment_notification();
DROP TRIGGER IF EXISTS enqueue_notification_channels ON workspace.notifications;
DROP FUNCTION IF EXISTS workspace.enqueue_notification_channels();
ALTER TABLE workspace.notification_deliveries SET SCHEMA urmail_notifications_0214_rollback;
ALTER TABLE workspace.notifications SET SCHEMA urmail_notifications_0214_rollback;
ALTER TABLE workspace.notification_preferences SET SCHEMA urmail_notifications_0214_rollback;
ALTER TABLE workspace.notification_types SET SCHEMA urmail_notifications_0214_rollback;
