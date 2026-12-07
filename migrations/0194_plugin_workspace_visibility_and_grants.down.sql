-- Revert W5 Plugin Visibility Policies & Mailbox Delegated Scope Grants
DROP INDEX IF EXISTS integration.idx_mailbox_plugin_grants_mailbox;
DROP TABLE IF EXISTS integration.mailbox_plugin_grants;
DROP TABLE IF EXISTS integration.plugin_visibility_policies;
