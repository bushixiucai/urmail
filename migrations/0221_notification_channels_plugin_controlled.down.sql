-- Restore the member-preference driven fan-out from migration 0214.
CREATE OR REPLACE FUNCTION workspace.enqueue_notification_channels() RETURNS trigger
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

DROP POLICY IF EXISTS enqueue_from_trigger ON workspace.notification_deliveries;
