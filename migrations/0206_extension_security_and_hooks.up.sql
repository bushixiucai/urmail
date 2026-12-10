-- 0206_extension_security_and_hooks.up.sql
-- Persist explicit theme signature verification state, approved v4 backend hooks,
-- and per-plugin independent approval challenge tokens.

ALTER TABLE integration.theme_packages
    ADD COLUMN IF NOT EXISTS signature_verified BOOLEAN NOT NULL DEFAULT false;

UPDATE integration.theme_packages
SET signature_verified = true
WHERE COALESCE(TRIM(signature), '') <> ''
  AND signature_verified = false;

ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS approved_backend_hooks JSONB NOT NULL DEFAULT '[]'::jsonb;

CREATE TABLE IF NOT EXISTS identity.approval_challenge_tokens (
    challenge_id TEXT NOT NULL REFERENCES identity.approval_challenges(id) ON DELETE CASCADE,
    plugin_id    TEXT NOT NULL,
    token_hash   TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (challenge_id, plugin_id)
);

CREATE INDEX IF NOT EXISTS idx_approval_challenge_tokens_lookup
    ON identity.approval_challenge_tokens (challenge_id, token_hash);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON identity.approval_challenge_tokens TO urmail_platform;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON identity.approval_challenge_tokens TO urmail_app;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_identity') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON identity.approval_challenge_tokens TO urmail_svc_identity;
    END IF;
END $$;
