-- Rollback ESM authorization columns and ops.recovery_mode_state.

DROP TABLE IF EXISTS ops.recovery_mode_state;

ALTER TABLE integration.themes
    DROP COLUMN IF EXISTS esm_render_mode,
    DROP COLUMN IF EXISTS esm_authorized_by,
    DROP COLUMN IF EXISTS esm_authorized_at,
    DROP COLUMN IF EXISTS esm_authorized_publisher,
    DROP COLUMN IF EXISTS esm_authorized;

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS esm_render_mode,
    DROP COLUMN IF EXISTS esm_authorized_by,
    DROP COLUMN IF EXISTS esm_authorized_at,
    DROP COLUMN IF EXISTS esm_authorized_publisher,
    DROP COLUMN IF EXISTS esm_authorized;
