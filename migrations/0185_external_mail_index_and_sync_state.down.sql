-- Revert external mail message index, sync run history, and admin BYO OAuth apps.

DROP POLICY IF EXISTS external_oauth_apps_isolation ON mailbox.external_oauth_apps;
DROP TABLE IF EXISTS mailbox.external_oauth_apps;

DROP POLICY IF EXISTS external_sync_runs_isolation ON mailbox.external_sync_runs;
DROP TABLE IF EXISTS mailbox.external_sync_runs;

DROP POLICY IF EXISTS external_messages_isolation ON mailbox.external_messages;
DROP TABLE IF EXISTS mailbox.external_messages;
