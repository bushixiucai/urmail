-- Rollback 0197: remove RLS policy, FKs, and oauth_client_secret_encrypted.

DROP POLICY IF EXISTS mailbox_plugin_grants_tenant ON integration.mailbox_plugin_grants;
ALTER TABLE integration.mailbox_plugin_grants DISABLE ROW LEVEL SECURITY;

ALTER TABLE integration.mailbox_plugin_grants
    DROP CONSTRAINT IF EXISTS fk_mailbox_plugin_grants_plugin;

ALTER TABLE integration.plugin_visibility_policies
    DROP CONSTRAINT IF EXISTS fk_plugin_visibility_policies_plugin;

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS oauth_client_secret_encrypted;
