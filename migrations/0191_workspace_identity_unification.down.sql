-- Revert W1 Identity Unification & Cold-Start Setup State
DROP TABLE IF EXISTS identity.setup_state;
DROP INDEX IF EXISTS identity.idx_admin_profiles_mailbox_id;
ALTER TABLE identity.admin_profiles DROP COLUMN IF EXISTS mailbox_id;
