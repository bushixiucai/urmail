CREATE SCHEMA IF NOT EXISTS identity;

CREATE TABLE identity.personal_access_tokens (
    id           BIGSERIAL PRIMARY KEY,
    tenant_id    BIGINT NOT NULL,
    mailbox_id   BIGINT NOT NULL,
    user_id      BIGINT NOT NULL,
    name         TEXT NOT NULL,
    prefix       TEXT NOT NULL UNIQUE,
    token_hash   TEXT NOT NULL,
    scopes       TEXT[] NOT NULL DEFAULT '{}',
    expires_at   TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_personal_access_tokens_tenant_mailbox
    ON identity.personal_access_tokens (tenant_id, mailbox_id);

CREATE INDEX idx_personal_access_tokens_user_id
    ON identity.personal_access_tokens (user_id);

ALTER TABLE identity.personal_access_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.personal_access_tokens FORCE ROW LEVEL SECURITY;

-- Fail-closed tenant & mailbox isolation: evaluates to NULL (no rows visible)
-- when urmail.tenant_id is unset or empty, and restricts to urmail.mailbox_id
-- whenever that session setting is present.
CREATE POLICY personal_access_tokens_isolation ON identity.personal_access_tokens
    USING (
        tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            nullif(current_setting('urmail.mailbox_id', true), '') IS NULL
            OR mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
        )
    )
    WITH CHECK (
        tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
        AND (
            nullif(current_setting('urmail.mailbox_id', true), '') IS NULL
            OR mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
        )
    );

CREATE TABLE identity.oauth_clients (
    id                 BIGSERIAL PRIMARY KEY,
    client_id          TEXT NOT NULL UNIQUE,
    client_secret_hash TEXT,
    tenant_id          BIGINT,
    name               TEXT NOT NULL,
    redirect_uris      TEXT[] NOT NULL DEFAULT '{}',
    grant_types        TEXT[] NOT NULL DEFAULT '{}',
    allowed_scopes     TEXT[] NOT NULL DEFAULT '{}',
    dynamic_registered BOOLEAN NOT NULL DEFAULT false,
    approved           BOOLEAN NOT NULL DEFAULT true,
    revoked_at         TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_oauth_clients_tenant_id
    ON identity.oauth_clients (tenant_id)
    WHERE tenant_id IS NOT NULL;

CREATE TABLE identity.oauth_authorization_codes (
    code_hash             TEXT PRIMARY KEY,
    client_id             TEXT NOT NULL,
    tenant_id             BIGINT NOT NULL,
    user_id               BIGINT NOT NULL,
    mailbox_id            BIGINT NOT NULL,
    redirect_uri          TEXT NOT NULL,
    scopes                TEXT[] NOT NULL DEFAULT '{}',
    code_challenge        TEXT NOT NULL,
    code_challenge_method TEXT NOT NULL DEFAULT 'S256',
    expires_at            TIMESTAMPTZ NOT NULL,
    consumed_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_oauth_authorization_codes_client_expires
    ON identity.oauth_authorization_codes (client_id, expires_at);

CREATE TABLE identity.oauth_tokens (
    id                 BIGSERIAL PRIMARY KEY,
    client_id          TEXT NOT NULL,
    tenant_id          BIGINT NOT NULL,
    user_id            BIGINT NOT NULL,
    mailbox_id         BIGINT NOT NULL,
    access_token_hash  TEXT NOT NULL UNIQUE,
    refresh_token_hash TEXT UNIQUE,
    family_id          TEXT,
    scopes             TEXT[] NOT NULL DEFAULT '{}',
    expires_at         TIMESTAMPTZ NOT NULL,
    rotated_at         TIMESTAMPTZ,
    revoked_at         TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_oauth_tokens_tenant_client
    ON identity.oauth_tokens (tenant_id, client_id);

CREATE INDEX idx_oauth_tokens_family_id
    ON identity.oauth_tokens (family_id)
    WHERE family_id IS NOT NULL;

ALTER TABLE identity.oauth_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.oauth_tokens FORCE ROW LEVEL SECURITY;

-- Fail-closed tenant isolation: evaluates to NULL (no rows visible) when
-- urmail.tenant_id is unset or empty.
CREATE POLICY oauth_tokens_tenant_isolation ON identity.oauth_tokens
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
