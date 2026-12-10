-- 0206_extension_security_and_hooks.down.sql

DROP TABLE IF EXISTS identity.approval_challenge_tokens;

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS approved_backend_hooks;

ALTER TABLE integration.theme_packages
    DROP COLUMN IF EXISTS signature_verified;
