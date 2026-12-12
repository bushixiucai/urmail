-- M5 (2.12.0)：冲突版本区与运行记录（设计 §4.4）。
-- loser_snapshot 是规范化模型（不含原文），不进审计 / 日志 / 指标；30 天到期清理。

CREATE TABLE workspace.sync_conflicts (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL,
    mailbox_id      bigint NOT NULL,
    source_id       bigint NOT NULL,
    kind            text NOT NULL,
    local_id        bigint,
    remote_key_hash text NOT NULL DEFAULT '',
    reason          text NOT NULL CHECK (reason IN ('lww_lost_local', 'lww_lost_remote', 'remote_deleted_local_edit',
                                                    'local_deleted_remote_edit', 'orphaned_local_edit', 'push_rejected',
                                                    'ping_pong')),
    loser           text NOT NULL CHECK (loser IN ('local', 'remote')),
    loser_snapshot  jsonb NOT NULL CHECK (octet_length(loser_snapshot::text) <= 65536),
    clock_info      jsonb NOT NULL DEFAULT '{}'::jsonb,
    detected_at     timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL DEFAULT now() + interval '30 days',
    resolved_at     timestamptz,
    resolution      text CHECK (resolution IN ('auto', 'restored', 'dismissed')),
    FOREIGN KEY (tenant_id, mailbox_id, source_id)
        REFERENCES workspace.dav_sources(tenant_id, mailbox_id, id) ON DELETE CASCADE
);
CREATE INDEX sync_conflicts_mailbox ON workspace.sync_conflicts (tenant_id, mailbox_id, detected_at DESC);
CREATE INDEX sync_conflicts_expiry  ON workspace.sync_conflicts (expires_at);

CREATE TABLE workspace.sync_runs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id   bigint NOT NULL,
    mailbox_id  bigint NOT NULL,
    source_id   bigint NOT NULL,
    started_at  timestamptz NOT NULL,
    finished_at timestamptz,
    trigger     text NOT NULL CHECK (trigger IN ('schedule', 'manual', 'local_write', 'resume', 'restore')),
    result      text NOT NULL CHECK (result IN ('ok', 'partial', 'failed', 'skipped', 'held', 'superseded')),
    error_code  text NOT NULL DEFAULT '',
    counts      jsonb NOT NULL DEFAULT '{}'::jsonb,
    FOREIGN KEY (tenant_id, mailbox_id, source_id)
        REFERENCES workspace.dav_sources(tenant_id, mailbox_id, id) ON DELETE CASCADE
);
CREATE INDEX sync_runs_source ON workspace.sync_runs (source_id, started_at DESC);

DO $$
DECLARE tbl text; role_name text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['sync_conflicts', 'sync_runs'] LOOP
        EXECUTE format('ALTER TABLE workspace.%I ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('CREATE POLICY mailbox_owner ON workspace.%I USING (
            tenant_id = nullif(current_setting(''urmail.tenant_id'', true), '''')::bigint
            AND mailbox_id = nullif(current_setting(''urmail.mailbox_id'', true), '''')::bigint
        ) WITH CHECK (
            tenant_id = nullif(current_setting(''urmail.tenant_id'', true), '''')::bigint
            AND mailbox_id = nullif(current_setting(''urmail.mailbox_id'', true), '''')::bigint
        )', tbl);
    END LOOP;
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA workspace TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.sync_conflicts, workspace.sync_runs TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE workspace.sync_conflicts_id_seq, workspace.sync_runs_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END $$;
