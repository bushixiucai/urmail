-- 0207_drop_legacy_external_mail_and_linked_accounts.down.sql

ALTER TABLE integration.plugin_account_links
    ADD COLUMN IF NOT EXISTS external_chat_id BIGINT;

UPDATE integration.plugin_account_links
SET external_chat_id = NULLIF(preferences->>'external_chat_id', '')::bigint
WHERE external_chat_id IS NULL
  AND (preferences->>'external_chat_id') ~ '^-?[0-9]+$';

CREATE TABLE IF NOT EXISTS mailbox.linked_accounts (
    id                    BIGSERIAL PRIMARY KEY,
    tenant_id             BIGINT NOT NULL DEFAULT 1,
    account_profile_id    BIGINT NOT NULL REFERENCES mailbox.account_profiles(id) ON DELETE CASCADE,
    provider              TEXT NOT NULL
        CHECK (provider IN ('local_dovecot', 'gmail', 'msgraph', 'generic_imap_smtp')),
    email_address         TEXT NOT NULL,
    local_mailbox_id      BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    imap_host             TEXT,
    imap_port             INT,
    smtp_host             TEXT,
    smtp_port             INT,
    credentials_encrypted BYTEA,
    oauth_app_id          BIGINT,
    sync_window_days      INT NOT NULL DEFAULT 90,
    sync_cursor_json      JSONB NOT NULL DEFAULT '{}'::jsonb,
    ai_consent_granted    BOOLEAN NOT NULL DEFAULT FALSE,
    admin_disabled        BOOLEAN NOT NULL DEFAULT FALSE,
    status                TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'disabled', 'error', 'revoked')),
    last_sync_at          TIMESTAMPTZ,
    last_error            TEXT,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS mailbox.external_messages (
    id                   BIGSERIAL PRIMARY KEY,
    tenant_id            BIGINT NOT NULL DEFAULT 1,
    account_profile_id   BIGINT NOT NULL REFERENCES mailbox.account_profiles(id) ON DELETE CASCADE,
    linked_account_id    BIGINT NOT NULL REFERENCES mailbox.linked_accounts(id) ON DELETE CASCADE,
    provider_native_id   TEXT NOT NULL,
    rfc_message_id       TEXT,
    thread_id            TEXT,
    folders              TEXT[] NOT NULL DEFAULT '{}',
    subject              TEXT NOT NULL DEFAULT '',
    sender               TEXT NOT NULL DEFAULT '',
    recipients           TEXT[] NOT NULL DEFAULT '{}',
    snippet              TEXT NOT NULL DEFAULT '',
    sent_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    is_read              BOOLEAN NOT NULL DEFAULT FALSE,
    is_starred           BOOLEAN NOT NULL DEFAULT FALSE,
    has_attachments      BOOLEAN NOT NULL DEFAULT FALSE,
    raw_size_bytes       BIGINT NOT NULL DEFAULT 0,
    sync_seq             BIGINT NOT NULL DEFAULT 0,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (linked_account_id, provider_native_id)
);

CREATE TABLE IF NOT EXISTS mailbox.external_sync_runs (
    id                BIGSERIAL PRIMARY KEY,
    tenant_id         BIGINT NOT NULL DEFAULT 1,
    linked_account_id BIGINT NOT NULL REFERENCES mailbox.linked_accounts(id) ON DELETE CASCADE,
    status            TEXT NOT NULL DEFAULT 'running',
    fetched_count     INT NOT NULL DEFAULT 0,
    error_message     TEXT,
    started_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at       TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS mailbox.external_oauth_apps (
    id                    BIGSERIAL PRIMARY KEY,
    tenant_id             BIGINT NOT NULL DEFAULT 1,
    provider              TEXT NOT NULL CHECK (provider IN ('gmail', 'msgraph')),
    client_id             TEXT NOT NULL,
    client_secret_enc     BYTEA NOT NULL,
    enabled               BOOLEAN NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, provider)
);
