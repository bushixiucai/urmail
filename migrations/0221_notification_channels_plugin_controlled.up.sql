-- Notification channel delivery is controlled by the channel plugin.
--
-- The core hands every workspace notification to each live binding of every
-- enabled, operator-approved plugin that declares a notification channel. The
-- plugin applies the member's own settings and decides what is forwarded.
-- workspace.notification_preferences keeps only the in-app choice; rows for
-- plugin channels are no longer consulted and are left in place for rollback.
CREATE OR REPLACE FUNCTION workspace.enqueue_notification_channels() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    INSERT INTO workspace.notification_deliveries(notification_id, channel, binding_id)
    SELECT DISTINCT NEW.id, 'plugin:' || pl.id || '/' || (c.value->>'id'), l.id
    FROM integration.plugin_account_links l
    JOIN integration.plugins pl ON pl.id=l.plugin_id AND pl.enabled AND pl.approved_by_operator
    JOIN integration.mailbox_plugin_grants g ON (g.tenant_id,g.mailbox_id,g.plugin_id)=(l.tenant_id,l.mailbox_id,l.plugin_id)
        AND g.revoked_at IS NULL AND g.added_to_workspace
    CROSS JOIN LATERAL jsonb_array_elements(
        CASE WHEN jsonb_typeof(pl.manifest->'providers'->'notification_channels')='array'
             THEN pl.manifest->'providers'->'notification_channels' ELSE '[]'::jsonb END) c(value)
    WHERE l.tenant_id=NEW.tenant_id AND l.mailbox_id=NEW.mailbox_id AND l.revoked_at IS NULL
        AND coalesce(c.value->>'id','')<>''
        AND (NEW.source_app<>'core:mail' OR l.delegated_scopes @> ARRAY['mail:read']);
    RETURN NEW;
END $$;

-- The table forces row level security but 0214 gave it no policy, so the
-- owner-executed trigger above could not insert (SQLSTATE 42501) and would
-- have aborted the notification write. Allow inserts only from trigger context.
DROP POLICY IF EXISTS enqueue_from_trigger ON workspace.notification_deliveries;
CREATE POLICY enqueue_from_trigger ON workspace.notification_deliveries FOR INSERT
    WITH CHECK (pg_trigger_depth() > 0);
