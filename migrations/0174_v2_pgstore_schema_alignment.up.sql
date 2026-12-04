-- Align v2 service schemas and public core tables with v2 PGStore contracts.

-- 1. identity.oauth_tokens: add refresh_expires_at required by oauth.TokenRecord.
ALTER TABLE identity.oauth_tokens
    ADD COLUMN IF NOT EXISTS refresh_expires_at TIMESTAMPTZ;

-- 2. compliance.read_audit_log: append-only audit log for compliance read grants.
CREATE TABLE IF NOT EXISTS compliance.read_audit_log (
    id                BIGSERIAL PRIMARY KEY,
    tenant_id         BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    grant_id          BIGINT NOT NULL DEFAULT 0,
    target_mailbox_id BIGINT NOT NULL DEFAULT 0,
    actor_user_id     BIGINT NOT NULL DEFAULT 0,
    action            TEXT NOT NULL,
    resource          TEXT NOT NULL,
    allowed           BOOLEAN NOT NULL,
    reason            TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS compliance_read_audit_log_tenant_created_idx
    ON compliance.read_audit_log (tenant_id, created_at DESC, id DESC);

ALTER TABLE compliance.read_audit_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE compliance.read_audit_log FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS compliance_read_audit_log_tenant_isolation ON compliance.read_audit_log;
CREATE POLICY compliance_read_audit_log_tenant_isolation ON compliance.read_audit_log
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 3. ops.migration_jobs: tenant-scoped mailbox migration jobs.
CREATE TABLE IF NOT EXISTS ops.migration_jobs (
    id              BIGSERIAL PRIMARY KEY,
    tenant_id       BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id      BIGINT NOT NULL DEFAULT 0,
    kind            TEXT NOT NULL,
    direction       TEXT NOT NULL,
    source_uri      TEXT NOT NULL DEFAULT '',
    target_uri      TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL,
    total_items     INTEGER NOT NULL DEFAULT 0,
    processed_items INTEGER NOT NULL DEFAULT 0,
    failed_items    INTEGER NOT NULL DEFAULT 0,
    error_message   TEXT NOT NULL DEFAULT '',
    created_by      BIGINT NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS ops_migration_jobs_tenant_created_idx
    ON ops.migration_jobs (tenant_id, created_at DESC, id DESC);

ALTER TABLE ops.migration_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE ops.migration_jobs FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS ops_migration_jobs_tenant_isolation ON ops.migration_jobs;
CREATE POLICY ops_migration_jobs_tenant_isolation ON ops.migration_jobs
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 4. public core tables: optimistic concurrency (version, updated_at) & v2 fields.
ALTER TABLE public.tenants
    ADD COLUMN IF NOT EXISTS quota_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE public.domains
    ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE public.mailboxes
    ADD COLUMN IF NOT EXISTS user_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE public.mailbox_aliases
    ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

-- 5. mailbox.openmail_* tables: v2 OpenMail API storage.
CREATE TABLE IF NOT EXISTS mailbox.openmail_folders (
    id           BIGSERIAL PRIMARY KEY,
    tenant_id    BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id   BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    special_use  TEXT NOT NULL DEFAULT '',
    unread_count INTEGER NOT NULL DEFAULT 0,
    total_count  INTEGER NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS openmail_folders_tenant_mailbox_idx
    ON mailbox.openmail_folders (tenant_id, mailbox_id, id);

CREATE TABLE IF NOT EXISTS mailbox.openmail_threads (
    id             BIGSERIAL PRIMARY KEY,
    tenant_id      BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id     BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    subject        TEXT NOT NULL DEFAULT '',
    message_count  INTEGER NOT NULL DEFAULT 0,
    unread_count   INTEGER NOT NULL DEFAULT 0,
    last_active_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS openmail_threads_tenant_mailbox_idx
    ON mailbox.openmail_threads (tenant_id, mailbox_id, last_active_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS mailbox.openmail_messages (
    id          BIGSERIAL PRIMARY KEY,
    tenant_id   BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id  BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    thread_id   BIGINT NOT NULL DEFAULT 0,
    folder_id   BIGINT NOT NULL DEFAULT 0,
    sender      TEXT NOT NULL DEFAULT '',
    recipients  TEXT[] NOT NULL DEFAULT '{}',
    subject     TEXT NOT NULL DEFAULT '',
    snippet     TEXT NOT NULL DEFAULT '',
    text_body   TEXT NOT NULL DEFAULT '',
    html_body   TEXT NOT NULL DEFAULT '',
    is_read     BOOLEAN NOT NULL DEFAULT false,
    is_starred  BOOLEAN NOT NULL DEFAULT false,
    is_archived BOOLEAN NOT NULL DEFAULT false,
    is_spam     BOOLEAN NOT NULL DEFAULT false,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS openmail_messages_tenant_mailbox_idx
    ON mailbox.openmail_messages (tenant_id, mailbox_id, folder_id, received_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS mailbox.openmail_attachments (
    id           BIGSERIAL PRIMARY KEY,
    tenant_id    BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id   BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    message_id   BIGINT NOT NULL REFERENCES mailbox.openmail_messages(id) ON DELETE CASCADE,
    filename     TEXT NOT NULL,
    content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
    size_bytes   BIGINT NOT NULL DEFAULT 0,
    content      BYTEA NOT NULL DEFAULT ''::bytea
);

CREATE INDEX IF NOT EXISTS openmail_attachments_tenant_msg_idx
    ON mailbox.openmail_attachments (tenant_id, mailbox_id, message_id, id);

CREATE TABLE IF NOT EXISTS mailbox.openmail_contacts (
    id         BIGSERIAL PRIMARY KEY,
    tenant_id  BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    email      TEXT NOT NULL DEFAULT '',
    phone      TEXT NOT NULL DEFAULT '',
    notes      TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS openmail_contacts_tenant_mailbox_idx
    ON mailbox.openmail_contacts (tenant_id, mailbox_id, id);

CREATE TABLE IF NOT EXISTS mailbox.openmail_calendar_events (
    id          BIGSERIAL PRIMARY KEY,
    tenant_id   BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id  BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    location    TEXT NOT NULL DEFAULT '',
    start_at    TIMESTAMPTZ NOT NULL,
    end_at      TIMESTAMPTZ NOT NULL,
    all_day     BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS openmail_calendar_events_tenant_mailbox_idx
    ON mailbox.openmail_calendar_events (tenant_id, mailbox_id, start_at, id);

DO $$
DECLARE
    tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'mailbox.openmail_folders',
        'mailbox.openmail_threads',
        'mailbox.openmail_messages',
        'mailbox.openmail_attachments',
        'mailbox.openmail_contacts',
        'mailbox.openmail_calendar_events'
    ]
    LOOP
        EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('ALTER TABLE %s FORCE ROW LEVEL SECURITY', tbl);
        EXECUTE format('DROP POLICY IF EXISTS openmail_tenant_isolation ON %s', tbl);
        EXECUTE format(
            'CREATE POLICY openmail_tenant_isolation ON %s ' ||
            'USING (tenant_id = NULLIF(current_setting(''urmail.tenant_id'', true), '''')::bigint) ' ||
            'WITH CHECK (tenant_id = NULLIF(current_setting(''urmail.tenant_id'', true), '''')::bigint)',
            tbl
        );
    END LOOP;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_compliance') THEN
        GRANT SELECT, INSERT ON compliance.read_audit_log TO urmail_svc_compliance;
        GRANT USAGE, SELECT ON SEQUENCE compliance.read_audit_log_id_seq TO urmail_svc_compliance;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_ops') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON ops.migration_jobs TO urmail_svc_ops;
        GRANT USAGE, SELECT ON SEQUENCE ops.migration_jobs_id_seq TO urmail_svc_ops;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_mailbox') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            mailbox.openmail_folders,
            mailbox.openmail_threads,
            mailbox.openmail_messages,
            mailbox.openmail_attachments,
            mailbox.openmail_contacts,
            mailbox.openmail_calendar_events
        TO urmail_svc_mailbox;
        GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA mailbox TO urmail_svc_mailbox;
    END IF;
END
$$;

-- 6. Grant runtime permissions on all v2 service schemas to urmail_app and urmail_platform.
DO $$
DECLARE
    svc_schema text;
    app_role text;
BEGIN
    FOREACH app_role IN ARRAY ARRAY['urmail_app', 'urmail_platform']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = app_role) THEN
            FOREACH svc_schema IN ARRAY ARRAY[
                'identity', 'provisioning', 'mailbox', 'messaging',
                'ai', 'compliance', 'integration', 'ops'
            ]
            LOOP
                EXECUTE format('GRANT USAGE ON SCHEMA %I TO %I', svc_schema, app_role);
                EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO %I', svc_schema, app_role);
                EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %I TO %I', svc_schema, app_role);
            END LOOP;
            -- compliance.read_audit_log is append-only for runtime roles.
            EXECUTE format('REVOKE UPDATE, DELETE ON compliance.read_audit_log FROM %I', app_role);
        END IF;
    END LOOP;
END
$$;
