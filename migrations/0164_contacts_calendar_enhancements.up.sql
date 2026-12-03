-- Contacts & Calendar enhancements: department column on mailbox_contacts
-- and auto-collected mailbox_recent_recipients with fail-closed RLS.

ALTER TABLE mailbox_contacts
  ADD COLUMN IF NOT EXISTS department text NOT NULL DEFAULT '' CHECK (length(department) <= 200);

CREATE TABLE IF NOT EXISTS mailbox_recent_recipients (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id bigint NOT NULL,
  mailbox_id bigint NOT NULL,
  email text NOT NULL CHECK (length(btrim(email)) BETWEEN 3 AND 254),
  display_name text NOT NULL DEFAULT '' CHECK (length(display_name) <= 200),
  use_count integer NOT NULL DEFAULT 1 CHECK (use_count >= 1),
  last_used_at timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS mailbox_recent_recipients_email_idx
  ON mailbox_recent_recipients (tenant_id, mailbox_id, lower(email));

ALTER TABLE mailbox_recent_recipients OWNER TO urmail_platform;
ALTER TABLE mailbox_recent_recipients ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON mailbox_recent_recipients
  USING (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  )
  WITH CHECK (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  );
REVOKE ALL ON mailbox_recent_recipients FROM PUBLIC, urmail_app, urmail_dovecot;
GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox_recent_recipients TO urmail_app;
