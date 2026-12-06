-- Extend OAuth 2.1 for dual-subject (mailbox & admin), trust tiers, RFC 8628 device flow, and registered client devices.

-- 1. Extend identity.oauth_clients with trust tier metadata.
ALTER TABLE identity.oauth_clients
    ADD COLUMN IF NOT EXISTS trust_tier TEXT NOT NULL DEFAULT 'standard'
        CHECK (trust_tier IN ('standard', 'official_public', 'approved', 'unverified')),
    ADD COLUMN IF NOT EXISTS is_official_public BOOLEAN NOT NULL DEFAULT FALSE;

-- 2. Extend identity.oauth_authorization_codes for dual-subject (mailbox | admin) and device binding.
ALTER TABLE identity.oauth_authorization_codes
    ALTER COLUMN user_id DROP NOT NULL,
    ALTER COLUMN mailbox_id DROP NOT NULL;

ALTER TABLE identity.oauth_authorization_codes
    ADD COLUMN IF NOT EXISTS sub_type TEXT NOT NULL DEFAULT 'mailbox'
        CHECK (sub_type IN ('mailbox', 'admin')),
    ADD COLUMN IF NOT EXISTS account_profile_id BIGINT,
    ADD COLUMN IF NOT EXISTS device_id TEXT NOT NULL DEFAULT '';

ALTER TABLE identity.oauth_authorization_codes
    DROP CONSTRAINT IF EXISTS oauth_authorization_codes_subject_check;
ALTER TABLE identity.oauth_authorization_codes
    ADD CONSTRAINT oauth_authorization_codes_subject_check CHECK (
        (sub_type = 'mailbox' AND (mailbox_id IS NOT NULL OR account_profile_id IS NOT NULL))
        OR (sub_type = 'admin' AND user_id IS NOT NULL)
    );

-- 3. Extend identity.oauth_tokens for dual-subject (mailbox | admin) and device binding.
ALTER TABLE identity.oauth_tokens
    ALTER COLUMN user_id DROP NOT NULL,
    ALTER COLUMN mailbox_id DROP NOT NULL;

ALTER TABLE identity.oauth_tokens
    ADD COLUMN IF NOT EXISTS sub_type TEXT NOT NULL DEFAULT 'mailbox'
        CHECK (sub_type IN ('mailbox', 'admin')),
    ADD COLUMN IF NOT EXISTS account_profile_id BIGINT,
    ADD COLUMN IF NOT EXISTS device_id TEXT NOT NULL DEFAULT '';

ALTER TABLE identity.oauth_tokens
    DROP CONSTRAINT IF EXISTS oauth_tokens_subject_check;
ALTER TABLE identity.oauth_tokens
    ADD CONSTRAINT oauth_tokens_subject_check CHECK (
        (sub_type = 'mailbox' AND (mailbox_id IS NOT NULL OR account_profile_id IS NOT NULL))
        OR (sub_type = 'admin' AND user_id IS NOT NULL)
    );

CREATE INDEX IF NOT EXISTS idx_oauth_tokens_account_profile
    ON identity.oauth_tokens (account_profile_id)
    WHERE account_profile_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_oauth_tokens_device_id
    ON identity.oauth_tokens (device_id)
    WHERE device_id <> '';

-- 4. RFC 8628 OAuth 2.0 Device Authorization Grant codes.
CREATE TABLE IF NOT EXISTS identity.oauth_device_codes (
    device_code_hash   TEXT PRIMARY KEY,
    user_code          TEXT NOT NULL UNIQUE,
    client_id          TEXT NOT NULL,
    sub_type           TEXT NOT NULL DEFAULT 'mailbox'
        CHECK (sub_type IN ('mailbox', 'admin')),
    scopes             TEXT[] NOT NULL DEFAULT '{}',
    status             TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'authorized', 'denied', 'expired', 'consumed')),
    tenant_id          BIGINT NOT NULL DEFAULT 1,
    user_id            BIGINT,
    mailbox_id         BIGINT,
    account_profile_id BIGINT,
    expires_at         TIMESTAMPTZ NOT NULL,
    interval_seconds   INTEGER NOT NULL DEFAULT 5,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_oauth_device_codes_client_expires
    ON identity.oauth_device_codes (client_id, expires_at);

CREATE INDEX IF NOT EXISTS idx_oauth_device_codes_expires_at
    ON identity.oauth_device_codes (expires_at);

-- 5. Registered client devices (desktop/mobile/web push & session binding).
CREATE TABLE IF NOT EXISTS identity.client_devices (
    id                   BIGSERIAL PRIMARY KEY,
    tenant_id            BIGINT NOT NULL DEFAULT 1,
    account_profile_id   BIGINT,
    user_id              BIGINT,
    device_id            TEXT NOT NULL,
    platform             TEXT NOT NULL DEFAULT '',
    device_name          TEXT NOT NULL DEFAULT '',
    push_provider        TEXT NOT NULL DEFAULT '',
    push_token_encrypted BYTEA,
    app_version          TEXT NOT NULL DEFAULT '',
    last_seen_at         TIMESTAMPTZ,
    revoked_at           TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, device_id)
);

CREATE INDEX IF NOT EXISTS idx_client_devices_account_profile
    ON identity.client_devices (tenant_id, account_profile_id)
    WHERE account_profile_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_client_devices_user_id
    ON identity.client_devices (tenant_id, user_id)
    WHERE user_id IS NOT NULL;

ALTER TABLE identity.client_devices ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.client_devices FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS client_devices_tenant_isolation ON identity.client_devices;
CREATE POLICY client_devices_tenant_isolation ON identity.client_devices
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 6. Grant runtime permissions to app, platform, and identity service roles.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_identity']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA identity TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON identity.oauth_device_codes, identity.client_devices TO %I',
                role_name
            );
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE identity.client_devices_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END
$$;
