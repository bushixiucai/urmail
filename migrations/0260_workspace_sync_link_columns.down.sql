-- 回退保护：存在可写链路（direction<>'pull'）时拒绝回退，避免丢失回写配置与基线。
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workspace.dav_sources WHERE direction <> 'pull') THEN
        RAISE EXCEPTION 'cannot roll back 0260: writable DAV sources exist; run "urmailctl sync disable-writable" first'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP INDEX IF EXISTS workspace.dav_source_items_state;
DROP INDEX IF EXISTS workspace.dav_source_items_resource;
DROP INDEX IF EXISTS workspace.dav_source_items_id;
ALTER TABLE workspace.dav_source_items
    DROP CONSTRAINT IF EXISTS dav_source_items_raw_cap,
    DROP COLUMN IF EXISTS last_synced_at,
    DROP COLUMN IF EXISTS last_error_code,
    DROP COLUMN IF EXISTS flip_window_start,
    DROP COLUMN IF EXISTS flip_count,
    DROP COLUMN IF EXISTS origin,
    DROP COLUMN IF EXISTS item_state,
    DROP COLUMN IF EXISTS base_model_digest,
    DROP COLUMN IF EXISTS base_version,
    DROP COLUMN IF EXISTS remote_modified_at,
    DROP COLUMN IF EXISTS remote_raw,
    DROP COLUMN IF EXISTS remote_etag,
    DROP COLUMN IF EXISTS remote_uid,
    DROP COLUMN IF EXISTS id;

DROP INDEX IF EXISTS workspace.dav_sources_due_v2;
ALTER TABLE workspace.dav_sources
    DROP CONSTRAINT IF EXISTS dav_sources_writable_needs_collection,
    DROP COLUMN IF EXISTS stats,
    DROP COLUMN IF EXISTS hold_deletes,
    DROP COLUMN IF EXISTS lease_until,
    DROP COLUMN IF EXISTS lease_owner,
    DROP COLUMN IF EXISTS backoff_until,
    DROP COLUMN IF EXISTS failure_count,
    DROP COLUMN IF EXISTS last_full_scan_at,
    DROP COLUMN IF EXISTS last_push_at,
    DROP COLUMN IF EXISTS last_pull_at,
    DROP COLUMN IF EXISTS writable_consent,
    DROP COLUMN IF EXISTS writable_enabled_at,
    DROP COLUMN IF EXISTS capabilities,
    DROP COLUMN IF EXISTS cursor_epoch,
    DROP COLUMN IF EXISTS remote_cursor,
    DROP COLUMN IF EXISTS cursor_kind,
    DROP COLUMN IF EXISTS state_reason,
    DROP COLUMN IF EXISTS sync_state,
    DROP COLUMN IF EXISTS delete_policy,
    DROP COLUMN IF EXISTS conflict_policy,
    DROP COLUMN IF EXISTS direction;
