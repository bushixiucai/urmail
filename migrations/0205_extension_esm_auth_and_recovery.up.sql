-- Add ESM authorization metadata columns to integration.plugins and integration.themes,
-- and create ops.recovery_mode_state for audited urmailctl host recovery.

ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS esm_authorized BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS esm_authorized_publisher TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS esm_authorized_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS esm_authorized_by BIGINT,
    ADD COLUMN IF NOT EXISTS esm_render_mode TEXT NOT NULL DEFAULT 'iframe';

ALTER TABLE integration.themes
    ADD COLUMN IF NOT EXISTS esm_authorized BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS esm_authorized_publisher TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS esm_authorized_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS esm_authorized_by BIGINT,
    ADD COLUMN IF NOT EXISTS esm_render_mode TEXT NOT NULL DEFAULT 'none';

CREATE TABLE IF NOT EXISTS ops.recovery_mode_state (
    id INT PRIMARY KEY CHECK (id = 1),
    active BOOLEAN NOT NULL DEFAULT FALSE,
    reason TEXT NOT NULL DEFAULT '',
    activated_by TEXT NOT NULL DEFAULT '',
    activated_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO ops.recovery_mode_state (id, active)
VALUES (1, FALSE)
ON CONFLICT (id) DO NOTHING;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT USAGE ON SCHEMA ops TO urmail_platform;
        GRANT SELECT, INSERT, UPDATE ON ops.recovery_mode_state TO urmail_platform;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_app') THEN
        GRANT SELECT, INSERT, UPDATE ON ops.recovery_mode_state TO urmail_app;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_ops') THEN
        GRANT SELECT, INSERT, UPDATE ON ops.recovery_mode_state TO urmail_svc_ops;
    END IF;
END $$;
