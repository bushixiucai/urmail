-- M4 archive.export@1：租户管理员发起的归档导出。导出产物是受限下载（限大小、限时、仅本租户管理员可下载）。
CREATE TABLE integration.archive_exports (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id       bigint NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    plugin_id       text   NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    target          text   NOT NULL CHECK (length(target) BETWEEN 1 AND 64),
    format          text   NOT NULL CHECK (length(format) BETWEEN 1 AND 64),
    requested_by    text   NOT NULL CHECK (length(requested_by) BETWEEN 1 AND 255),
    mailbox_ids     bigint[] NOT NULL CHECK (cardinality(mailbox_ids) BETWEEN 1 AND 50),
    folder          text   NOT NULL DEFAULT 'INBOX' CHECK (length(folder) BETWEEN 1 AND 128),
    date_from       timestamptz,
    date_to         timestamptz,
    include_attachments boolean NOT NULL DEFAULT false,
    max_messages    integer NOT NULL CHECK (max_messages BETWEEN 1 AND 100000),
    status          text   NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'canceled', 'expired')),
    message_count   integer NOT NULL DEFAULT 0,
    total_bytes     bigint  NOT NULL DEFAULT 0,
    artifact_name   text,
    artifact_type   text,
    artifact_size   bigint,
    artifact        bytea,
    reference       text   CHECK (reference IS NULL OR length(reference) <= 512),
    expires_at      timestamptz,
    lease_until     timestamptz,
    attempt         integer NOT NULL DEFAULT 0,
    error_code      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    CHECK (artifact IS NULL OR octet_length(artifact) <= 33554432)
);
CREATE INDEX archive_exports_due ON integration.archive_exports (created_at, id) WHERE status = 'queued';
CREATE INDEX archive_exports_lease ON integration.archive_exports (lease_until) WHERE status = 'running';
CREATE INDEX archive_exports_tenant ON integration.archive_exports (tenant_id, created_at DESC);

ALTER TABLE integration.archive_exports ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.archive_exports FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.archive_exports
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.archive_exports TO %I', grantee);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.archive_exports_id_seq TO %I', grantee);
        END IF;
    END LOOP;
END $$;
