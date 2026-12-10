CREATE SCHEMA urmail_plugin_events_0217_rollback;
REVOKE ALL ON SCHEMA urmail_plugin_events_0217_rollback FROM PUBLIC;
ALTER TABLE integration.plugin_event_deliveries SET SCHEMA urmail_plugin_events_0217_rollback;
-- The v4 watcher can advance last_uid. Reattach a generation only if v4 left the cursor untouched.
CREATE TABLE urmail_plugin_events_0217_rollback.watermarks AS
    SELECT tenant_id,mailbox_id,folder,last_uid,updated_at,uid_validity FROM mailbox.inbound_watermarks WITH NO DATA;
DO $preserve$
DECLARE tenant bigint;
BEGIN
  FOR tenant IN SELECT id FROM public.tenants LOOP
    PERFORM set_config('urmail.tenant_id',tenant::text,true);
    INSERT INTO urmail_plugin_events_0217_rollback.watermarks
        SELECT tenant_id,mailbox_id,folder,last_uid,updated_at,uid_validity FROM mailbox.inbound_watermarks WHERE tenant_id=tenant;
  END LOOP;
END $preserve$;
ALTER TABLE mailbox.inbound_watermarks DROP COLUMN uid_validity;
