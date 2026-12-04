-- Reverse 0174_v2_pgstore_schema_alignment.

DROP TABLE IF EXISTS mailbox.openmail_calendar_events;
DROP TABLE IF EXISTS mailbox.openmail_contacts;
DROP TABLE IF EXISTS mailbox.openmail_attachments;
DROP TABLE IF EXISTS mailbox.openmail_messages;
DROP TABLE IF EXISTS mailbox.openmail_threads;
DROP TABLE IF EXISTS mailbox.openmail_folders;

ALTER TABLE public.mailbox_aliases
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS version;

ALTER TABLE public.mailboxes
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS user_id;

ALTER TABLE public.domains
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS version;

ALTER TABLE public.tenants
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS quota_bytes;

DROP TABLE IF EXISTS ops.migration_jobs;
DROP TABLE IF EXISTS compliance.read_audit_log;

ALTER TABLE identity.oauth_tokens
    DROP COLUMN IF EXISTS refresh_expires_at;
