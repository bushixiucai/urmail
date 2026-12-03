DROP FUNCTION IF EXISTS urmail_dovecot_password_hash(bigint, bigint, text, boolean, text, text);
DROP TABLE IF EXISTS mailbox_app_passwords;
DROP TABLE IF EXISTS mailbox_forwarding_targets;
DROP TABLE IF EXISTS labels;
DROP TABLE IF EXISTS snoozes;
DROP TRIGGER IF EXISTS mailbox_totp_encrypted_writes ON mailboxes;
ALTER TABLE mailboxes
  DROP COLUMN IF EXISTS credential_version,
  DROP COLUMN IF EXISTS mfa_recovery_codes,
  DROP COLUMN IF EXISTS mfa_secret,
  DROP COLUMN IF EXISTS mfa_enabled;
