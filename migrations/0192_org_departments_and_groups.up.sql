-- W3 Organization Departments, Groups & Directory Visibility (W-07)
CREATE TABLE IF NOT EXISTS identity.departments (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 1,
    parent_id BIGINT REFERENCES identity.departments(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    slug TEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    manager_mailbox_id BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_identity_departments_parent ON identity.departments (parent_id);

CREATE TABLE IF NOT EXISTS identity.department_members (
    department_id BIGINT NOT NULL REFERENCES identity.departments(id) ON DELETE CASCADE,
    mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    is_primary BOOLEAN NOT NULL DEFAULT true,
    title TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (department_id, mailbox_id)
);

CREATE INDEX IF NOT EXISTS idx_identity_department_members_mailbox ON identity.department_members (mailbox_id);

CREATE TABLE IF NOT EXISTS identity.groups (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 1,
    name TEXT NOT NULL,
    slug TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    alias_email TEXT,
    domain_id BIGINT REFERENCES public.domains(id) ON DELETE SET NULL,
    sync_alias BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, slug)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_identity_groups_alias_email
    ON identity.groups (lower(alias_email))
    WHERE alias_email IS NOT NULL;

CREATE TABLE IF NOT EXISTS identity.group_members (
    group_id BIGINT NOT NULL REFERENCES identity.groups(id) ON DELETE CASCADE,
    mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('member', 'owner')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (group_id, mailbox_id)
);

CREATE INDEX IF NOT EXISTS idx_identity_group_members_mailbox ON identity.group_members (mailbox_id);

CREATE TABLE IF NOT EXISTS identity.directory_settings (
    id SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    visibility_policy TEXT NOT NULL DEFAULT 'all'
        CHECK (visibility_policy IN ('all', 'domain', 'department')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO identity.directory_settings (id, visibility_policy)
VALUES (1, 'all')
ON CONFLICT (id) DO NOTHING;

DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app', 'urmail_svc_identity', 'urmail_identity']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA identity TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON identity.departments, identity.department_members, identity.groups, identity.group_members, identity.directory_settings TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE identity.departments_id_seq, identity.groups_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END
$$;
