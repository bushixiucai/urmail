-- External mail message index, sync run history, and admin BYO OAuth apps.

-- 1. mailbox.external_messages: indexed metadata for synced external messages.
CREATE TABLE IF NOT EXISTS mailbox.external_messages (
    id                 BIGSERIAL PRIMARY KEY,
    tenant_id          BIGINT NOT NULL DEFAULT 1,
    account_profile_id BIGINT NOT NULL REFERENCES mailbox.account_profiles(id) ON DELETE CASCADE,
    linked_account_id  BIGINT NOT NULL REFERENCES mailbox.linked_accounts(id) ON DELETE CASCADE,
    provider_native_id TEXT NOT NULL,
    thread_native_id   TEXT,
    folder_labels      TEXT[] NOT NULL DEFAULT '{}',
    subject            TEXT,
    from_addr          TEXT,
    to_addrs           TEXT[],
    snippet            TEXT,
    sent_at            TIMESTAMPTZ,
    is_unread          BOOLEAN NOT NULL DEFAULT TRUE,
    is_starred         BOOLEAN NOT NULL DEFAULT FALSE,
    has_attachments    BOOLEAN NOT NULL DEFAULT FALSE,
    sync_seq           BIGINT NOT NULL DEFAULT 0,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (linked_account_id, provider_native_id)
);

CREATE INDEX IF NOT EXISTS idx_external_messages_profile_sent
    ON mailbox.external_messages (tenant_id, account_profile_id, sent_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_external_messages_linked_seq
    ON mailbox.external_messages (linked_account_id, sync_seq DESC);

CREATE INDEX IF NOT EXISTS idx_external_messages_folders_gin
    ON mailbox.external_messages USING GIN (folder_labels);

ALTER TABLE mailbox.external_messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.external_messages FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS external_messages_isolation ON mailbox.external_messages;
CREATE POLICY external_messages_isolation ON mailbox.external_messages
    USING (
        tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            NULLIF(current_setting('urmail.profile_id', true), '') IS NULL
            OR account_profile_id = NULLIF(current_setting('urmail.profile_id', true), '')::bigint
        )
    )
    WITH CHECK (
        tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            NULLIF(current_setting('urmail.profile_id', true), '') IS NULL
            OR account_profile_id = NULLIF(current_setting('urmail.profile_id', true), '')::bigint
        )
    );

-- 2. mailbox.external_sync_runs: sync execution history and error tracking.
CREATE TABLE IF NOT EXISTS mailbox.external_sync_runs (
    id                 BIGSERIAL PRIMARY KEY,
    tenant_id          BIGINT NOT NULL DEFAULT 1,
    account_profile_id BIGINT NOT NULL REFERENCES mailbox.account_profiles(id) ON DELETE CASCADE,
    linked_account_id  BIGINT NOT NULL REFERENCES mailbox.linked_accounts(id) ON DELETE CASCADE,
    status             TEXT NOT NULL DEFAULT 'running'
        CHECK (status IN ('running', 'succeeded', 'failed', 'cancelled')),
    messages_fetched   INTEGER NOT NULL DEFAULT 0,
    messages_upserted  INTEGER NOT NULL DEFAULT 0,
    messages_deleted   INTEGER NOT NULL DEFAULT 0,
    cursor_before      JSONB NOT NULL DEFAULT '{}'::jsonb,
    cursor_after       JSONB NOT NULL DEFAULT '{}'::jsonb,
    error_code         TEXT,
    error_message      TEXT,
    started_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at        TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_external_sync_runs_linked_started
    ON mailbox.external_sync_runs (linked_account_id, started_at DESC, id DESC);

ALTER TABLE mailbox.external_sync_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.external_sync_runs FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS external_sync_runs_isolation ON mailbox.external_sync_runs;
CREATE POLICY external_sync_runs_isolation ON mailbox.external_sync_runs
    USING (
        tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            NULLIF(current_setting('urmail.profile_id', true), '') IS NULL
            OR account_profile_id = NULLIF(current_setting('urmail.profile_id', true), '')::bigint
        )
    )
    WITH CHECK (
        tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            NULLIF(current_setting('urmail.profile_id', true), '') IS NULL
            OR account_profile_id = NULLIF(current_setting('urmail.profile_id', true), '')::bigint
        )
    );

-- 3. mailbox.external_oauth_apps: admin-configured BYO Google/Microsoft OAuth apps.
CREATE TABLE IF NOT EXISTS mailbox.external_oauth_apps (
    id                      BIGSERIAL PRIMARY KEY,
    tenant_id               BIGINT NOT NULL DEFAULT 1,
    provider                TEXT NOT NULL CHECK (provider IN ('gmail', 'msgraph')),
    client_id               TEXT NOT NULL,
    client_secret_encrypted BYTEA NOT NULL,
    enabled                 BOOLEAN NOT NULL DEFAULT TRUE,
    redirect_uri            TEXT NOT NULL DEFAULT '',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, provider)
);

ALTER TABLE mailbox.external_oauth_apps ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.external_oauth_apps FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS external_oauth_apps_isolation ON mailbox.external_oauth_apps;
CREATE POLICY external_oauth_apps_isolation ON mailbox.external_oauth_apps
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 4. Grant runtime permissions to app, platform, and mailbox service roles.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_mailbox']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA mailbox TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox.external_messages, mailbox.external_sync_runs, mailbox.external_oauth_apps TO %I',
                role_name
            );
            EXECUTE format(
                'GRANT USAGE, SELECT ON SEQUENCE mailbox.external_messages_id_seq, mailbox.external_sync_runs_id_seq, mailbox.external_oauth_apps_id_seq TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;
