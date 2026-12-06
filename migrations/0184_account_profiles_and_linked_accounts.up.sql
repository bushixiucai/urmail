-- Unified account profiles and multi-provider linked mail accounts.

CREATE SCHEMA IF NOT EXISTS mailbox;

-- 1. mailbox.account_profiles: unified webmail/client identity across local & external accounts.
CREATE TABLE IF NOT EXISTS mailbox.account_profiles (
    id                   BIGSERIAL PRIMARY KEY,
    tenant_id            BIGINT NOT NULL DEFAULT 1,
    primary_mailbox_id   BIGINT UNIQUE REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    email_identifier     TEXT NOT NULL,
    display_name         TEXT,
    is_external_only     BOOLEAN NOT NULL DEFAULT FALSE,
    password_hash        TEXT,
    mfa_enabled          BOOLEAN NOT NULL DEFAULT FALSE,
    mfa_secret_encrypted BYTEA,
    status               TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'disabled', 'locked', 'deleted')),
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_account_profiles_tenant_email
    ON mailbox.account_profiles (tenant_id, lower(email_identifier));

-- Backfill 1:1 account_profiles for existing public.mailboxes.
INSERT INTO mailbox.account_profiles (
    tenant_id,
    primary_mailbox_id,
    email_identifier,
    display_name,
    is_external_only,
    password_hash,
    status,
    created_at,
    updated_at
)
SELECT
    m.tenant_id,
    m.id,
    m.address,
    m.display_name,
    FALSE,
    m.password_hash,
    m.status,
    m.created_at,
    COALESCE(m.updated_at, m.created_at, now())
FROM public.mailboxes m
ON CONFLICT (primary_mailbox_id) DO NOTHING;

-- 2. mailbox.linked_accounts: connected local Dovecot or external (Gmail/MSGraph/IMAP+SMTP) accounts.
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

CREATE INDEX IF NOT EXISTS idx_linked_accounts_tenant_profile
    ON mailbox.linked_accounts (tenant_id, account_profile_id);

CREATE UNIQUE INDEX IF NOT EXISTS idx_linked_accounts_local_mailbox_uniq
    ON mailbox.linked_accounts (local_mailbox_id)
    WHERE provider = 'local_dovecot' AND local_mailbox_id IS NOT NULL;

-- Backfill local_dovecot linked_accounts for existing local mailboxes.
INSERT INTO mailbox.linked_accounts (
    tenant_id,
    account_profile_id,
    provider,
    email_address,
    local_mailbox_id,
    status,
    created_at,
    updated_at
)
SELECT
    ap.tenant_id,
    ap.id,
    'local_dovecot',
    ap.email_identifier,
    ap.primary_mailbox_id,
    CASE WHEN ap.status = 'active' THEN 'active' ELSE 'disabled' END,
    ap.created_at,
    ap.updated_at
FROM mailbox.account_profiles ap
WHERE ap.primary_mailbox_id IS NOT NULL
ON CONFLICT DO NOTHING;

-- 3. Transaction-level RLS on account_profiles and linked_accounts.
ALTER TABLE mailbox.account_profiles ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.account_profiles FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS account_profiles_isolation ON mailbox.account_profiles;
CREATE POLICY account_profiles_isolation ON mailbox.account_profiles
    USING (
        tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            NULLIF(current_setting('urmail.profile_id', true), '') IS NULL
            OR id = NULLIF(current_setting('urmail.profile_id', true), '')::bigint
        )
    )
    WITH CHECK (
        tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            NULLIF(current_setting('urmail.profile_id', true), '') IS NULL
            OR id = NULLIF(current_setting('urmail.profile_id', true), '')::bigint
        )
    );

ALTER TABLE mailbox.linked_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.linked_accounts FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS linked_accounts_isolation ON mailbox.linked_accounts;
CREATE POLICY linked_accounts_isolation ON mailbox.linked_accounts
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
                'GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox.account_profiles, mailbox.linked_accounts TO %I',
                role_name
            );
            EXECUTE format(
                'GRANT USAGE, SELECT ON SEQUENCE mailbox.account_profiles_id_seq, mailbox.linked_accounts_id_seq TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;
