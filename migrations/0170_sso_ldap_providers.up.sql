CREATE SCHEMA IF NOT EXISTS identity;

CREATE TABLE identity.sso_providers (
    id               BIGSERIAL PRIMARY KEY,
    tenant_id        BIGINT NOT NULL,
    name             TEXT NOT NULL,
    protocol         TEXT NOT NULL CHECK (protocol IN ('oidc', 'saml', 'ldap')),
    enabled          BOOLEAN NOT NULL DEFAULT false,
    config_encrypted TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_sso_providers_tenant_id
    ON identity.sso_providers (tenant_id);

ALTER TABLE identity.sso_providers ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.sso_providers FORCE ROW LEVEL SECURITY;

CREATE POLICY sso_providers_tenant_isolation ON identity.sso_providers
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE identity.sso_identities (
    id               BIGSERIAL PRIMARY KEY,
    tenant_id        BIGINT NOT NULL,
    provider_id      BIGINT NOT NULL REFERENCES identity.sso_providers(id) ON DELETE CASCADE,
    external_subject TEXT NOT NULL,
    user_id          BIGINT NOT NULL,
    mailbox_id       BIGINT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, provider_id, external_subject)
);

CREATE INDEX idx_sso_identities_tenant_user
    ON identity.sso_identities (tenant_id, user_id);

ALTER TABLE identity.sso_identities ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.sso_identities FORCE ROW LEVEL SECURITY;

CREATE POLICY sso_identities_tenant_isolation ON identity.sso_identities
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE identity.ldap_sync_runs (
    id             BIGSERIAL PRIMARY KEY,
    tenant_id      BIGINT NOT NULL,
    provider_id    BIGINT NOT NULL REFERENCES identity.sso_providers(id) ON DELETE CASCADE,
    status         TEXT NOT NULL,
    users_created  INT NOT NULL DEFAULT 0,
    users_updated  INT NOT NULL DEFAULT 0,
    users_disabled INT NOT NULL DEFAULT 0,
    error          TEXT,
    started_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at    TIMESTAMPTZ
);

CREATE INDEX idx_ldap_sync_runs_tenant_provider
    ON identity.ldap_sync_runs (tenant_id, provider_id, started_at DESC);

ALTER TABLE identity.ldap_sync_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.ldap_sync_runs FORCE ROW LEVEL SECURITY;

CREATE POLICY ldap_sync_runs_tenant_isolation ON identity.ldap_sync_runs
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
