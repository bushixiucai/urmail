-- M5 (2.12.0) 可写来源 / 双向同步：链路配置与映射列（设计 §4.1）。
-- 存量来源行全部落在 direction='pull'、sync_state='active'；存量映射行落在 item_state='synced'、
-- remote_etag=''。etag / raw 在首次拉取时懒回填，迁移里不联网。

ALTER TABLE workspace.dav_sources
    ADD COLUMN direction       text NOT NULL DEFAULT 'pull'
        CONSTRAINT dav_sources_direction_check CHECK (direction IN ('pull', 'push', 'both')),
    ADD COLUMN conflict_policy text NOT NULL DEFAULT 'lww'
        CONSTRAINT dav_sources_conflict_policy_check CHECK (conflict_policy IN ('lww', 'remote_wins', 'local_wins')),
    ADD COLUMN delete_policy   text NOT NULL DEFAULT 'propagate'
        CONSTRAINT dav_sources_delete_policy_check CHECK (delete_policy IN ('propagate', 'local_only')),
    ADD COLUMN sync_state      text NOT NULL DEFAULT 'active'
        CONSTRAINT dav_sources_sync_state_check
        CHECK (sync_state IN ('initial_sync', 'active', 'degraded', 'needs_attention', 'paused', 'suspended')),
    ADD COLUMN state_reason    text NOT NULL DEFAULT ''
        CONSTRAINT dav_sources_state_reason_check CHECK (length(state_reason) <= 64),
    ADD COLUMN cursor_kind     text NOT NULL DEFAULT 'none'
        CONSTRAINT dav_sources_cursor_kind_check CHECK (cursor_kind IN ('none', 'ctag', 'sync_token', 'provider')),
    ADD COLUMN remote_cursor   text NOT NULL DEFAULT ''
        CONSTRAINT dav_sources_remote_cursor_check CHECK (length(remote_cursor) <= 2048),
    ADD COLUMN cursor_epoch    bigint NOT NULL DEFAULT 1,
    ADD COLUMN capabilities    jsonb  NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN writable_enabled_at timestamptz,
    ADD COLUMN writable_consent    text NOT NULL DEFAULT '',
    ADD COLUMN last_pull_at timestamptz,
    ADD COLUMN last_push_at timestamptz,
    ADD COLUMN last_full_scan_at timestamptz,
    ADD COLUMN failure_count  integer NOT NULL DEFAULT 0,
    ADD COLUMN backoff_until  timestamptz,
    ADD COLUMN lease_owner    text,
    ADD COLUMN lease_until    timestamptz,
    ADD COLUMN hold_deletes   boolean NOT NULL DEFAULT false,
    ADD COLUMN stats          jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE workspace.dav_sources
    ADD CONSTRAINT dav_sources_writable_needs_collection
    CHECK (direction = 'pull' OR collection_id IS NOT NULL);

CREATE INDEX dav_sources_due_v2 ON workspace.dav_sources (next_sync_at)
    WHERE revoked_at IS NULL AND sync_state IN ('active', 'degraded', 'initial_sync');

ALTER TABLE workspace.dav_source_items
    ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY NOT NULL,
    ADD COLUMN remote_uid         text   NOT NULL DEFAULT '',
    ADD COLUMN remote_etag        text   NOT NULL DEFAULT '',
    ADD COLUMN remote_raw         bytea,
    ADD COLUMN remote_modified_at timestamptz,
    ADD COLUMN base_version       bigint NOT NULL DEFAULT 0,
    ADD COLUMN base_model_digest  text   NOT NULL DEFAULT '',
    ADD COLUMN item_state         text   NOT NULL DEFAULT 'synced'
        CONSTRAINT dav_source_items_item_state_check
        CHECK (item_state IN ('synced', 'pending_create', 'pending_update', 'pending_delete',
                              'held_delete', 'held_sched', 'readonly_item', 'blocked', 'suppressed',
                              'remote_gone', 'deleted')),
    ADD COLUMN origin             text   NOT NULL DEFAULT 'remote'
        CONSTRAINT dav_source_items_origin_check CHECK (origin IN ('remote', 'local')),
    ADD COLUMN flip_count         integer NOT NULL DEFAULT 0,
    ADD COLUMN flip_window_start  timestamptz,
    ADD COLUMN last_error_code    text   NOT NULL DEFAULT '',
    ADD COLUMN last_synced_at     timestamptz,
    ADD CONSTRAINT dav_source_items_raw_cap CHECK (remote_raw IS NULL OR octet_length(remote_raw) <= 262144);

CREATE UNIQUE INDEX dav_source_items_id ON workspace.dav_source_items (id);
CREATE UNIQUE INDEX dav_source_items_resource
    ON workspace.dav_source_items (source_id, resource_id) WHERE item_state <> 'deleted';
CREATE INDEX dav_source_items_state ON workspace.dav_source_items (source_id, item_state)
    WHERE item_state NOT IN ('synced', 'deleted');

COMMENT ON COLUMN workspace.dav_source_items.remote_raw IS
    'Privacy-sensitive copy of the last accepted upstream payload (patch baseline, <=256 KiB). Never logged or audited.';

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT USAGE, SELECT ON SEQUENCE workspace.dav_source_items_id_seq TO urmail_platform;
    END IF;
END $$;
