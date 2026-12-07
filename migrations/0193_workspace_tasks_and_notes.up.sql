-- W4 Workspace Core Apps: Tasks & Notes Schema (W-06 / W-17)
CREATE SCHEMA IF NOT EXISTS workspace;

CREATE TABLE IF NOT EXISTS workspace.tasks (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 1,
    creator_mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    assignee_mailbox_id BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'todo' CHECK (status IN ('todo', 'in_progress', 'done', 'archived')),
    priority TEXT NOT NULL DEFAULT 'medium' CHECK (priority IN ('low', 'medium', 'high', 'urgent')),
    due_at TIMESTAMPTZ,
    position INT NOT NULL DEFAULT 0,
    scope_type TEXT NOT NULL DEFAULT 'personal' CHECK (scope_type IN ('personal', 'department', 'group', 'team')),
    scope_id BIGINT,
    source_folder TEXT,
    source_message_uid BIGINT,
    source_subject TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_workspace_tasks_tenant_status ON workspace.tasks (tenant_id, status, position);
CREATE INDEX IF NOT EXISTS idx_workspace_tasks_creator ON workspace.tasks (creator_mailbox_id);
CREATE INDEX IF NOT EXISTS idx_workspace_tasks_assignee ON workspace.tasks (assignee_mailbox_id);

CREATE TABLE IF NOT EXISTS workspace.note_spaces (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 1,
    name TEXT NOT NULL,
    visibility TEXT NOT NULL DEFAULT 'personal' CHECK (visibility IN ('personal', 'department', 'group', 'team')),
    scope_id BIGINT,
    owner_mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_workspace_note_spaces_tenant ON workspace.note_spaces (tenant_id, visibility);

CREATE TABLE IF NOT EXISTS workspace.notes (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 1,
    space_id BIGINT NOT NULL REFERENCES workspace.note_spaces(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    content_md TEXT NOT NULL DEFAULT '',
    author_mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    updated_by_mailbox_id BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    version INT NOT NULL DEFAULT 1,
    linked_task_ids BIGINT[] NOT NULL DEFAULT '{}'::bigint[],
    linked_message_refs JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_workspace_notes_space ON workspace.notes (space_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS workspace.note_revisions (
    id BIGSERIAL PRIMARY KEY,
    note_id BIGINT NOT NULL REFERENCES workspace.notes(id) ON DELETE CASCADE,
    version INT NOT NULL,
    title TEXT NOT NULL,
    content_md TEXT NOT NULL,
    editor_mailbox_id BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_workspace_note_revisions_note ON workspace.note_revisions (note_id, version DESC);

CREATE TABLE IF NOT EXISTS workspace.note_comments (
    id BIGSERIAL PRIMARY KEY,
    note_id BIGINT NOT NULL REFERENCES workspace.notes(id) ON DELETE CASCADE,
    author_mailbox_id BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_workspace_note_comments_note ON workspace.note_comments (note_id, created_at ASC);

CREATE TABLE IF NOT EXISTS workspace.note_attachments (
    id BIGSERIAL PRIMARY KEY,
    note_id BIGINT NOT NULL REFERENCES workspace.notes(id) ON DELETE CASCADE,
    filename TEXT NOT NULL,
    mime_type TEXT NOT NULL CHECK (mime_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif')),
    size_bytes INT NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 5242880),
    sha256 TEXT NOT NULL,
    data BYTEA NOT NULL,
    uploaded_by_mailbox_id BIGINT REFERENCES public.mailboxes(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_workspace_note_attachments_note ON workspace.note_attachments (note_id);

DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_workspace']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA workspace TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON workspace.tasks, workspace.note_spaces, workspace.notes, workspace.note_revisions, workspace.note_comments, workspace.note_attachments TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE workspace.tasks_id_seq, workspace.note_spaces_id_seq, workspace.notes_id_seq, workspace.note_revisions_id_seq, workspace.note_comments_id_seq, workspace.note_attachments_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END
$$;
