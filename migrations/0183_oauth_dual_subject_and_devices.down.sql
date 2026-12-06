-- Revert dual-subject OAuth 2.1 extensions, device flow codes, and client devices.

DROP POLICY IF EXISTS client_devices_tenant_isolation ON identity.client_devices;
DROP TABLE IF EXISTS identity.client_devices;
DROP TABLE IF EXISTS identity.oauth_device_codes;

DROP INDEX IF EXISTS identity.idx_oauth_tokens_device_id;
DROP INDEX IF EXISTS identity.idx_oauth_tokens_account_profile;

ALTER TABLE identity.oauth_tokens
    DROP CONSTRAINT IF EXISTS oauth_tokens_subject_check,
    DROP COLUMN IF EXISTS device_id,
    DROP COLUMN IF EXISTS account_profile_id,
    DROP COLUMN IF EXISTS sub_type;

UPDATE identity.oauth_tokens
SET user_id = COALESCE(user_id, 0),
    mailbox_id = COALESCE(mailbox_id, 0)
WHERE user_id IS NULL OR mailbox_id IS NULL;

ALTER TABLE identity.oauth_tokens
    ALTER COLUMN user_id SET NOT NULL,
    ALTER COLUMN mailbox_id SET NOT NULL;

ALTER TABLE identity.oauth_authorization_codes
    DROP CONSTRAINT IF EXISTS oauth_authorization_codes_subject_check,
    DROP COLUMN IF EXISTS device_id,
    DROP COLUMN IF EXISTS account_profile_id,
    DROP COLUMN IF EXISTS sub_type;

UPDATE identity.oauth_authorization_codes
SET user_id = COALESCE(user_id, 0),
    mailbox_id = COALESCE(mailbox_id, 0)
WHERE user_id IS NULL OR mailbox_id IS NULL;

ALTER TABLE identity.oauth_authorization_codes
    ALTER COLUMN user_id SET NOT NULL,
    ALTER COLUMN mailbox_id SET NOT NULL;

ALTER TABLE identity.oauth_clients
    DROP COLUMN IF EXISTS is_official_public,
    DROP COLUMN IF EXISTS trust_tier;
