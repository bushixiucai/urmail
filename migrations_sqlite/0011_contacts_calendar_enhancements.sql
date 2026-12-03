-- Contacts & Calendar enhancements: department column and mailbox_recent_recipients.
ALTER TABLE mailbox_contacts ADD COLUMN department TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS "mailbox_recent_recipients" (
  "id" INTEGER PRIMARY KEY,
  "tenant_id" INTEGER NOT NULL,
  "mailbox_id" INTEGER NOT NULL,
  "email" TEXT NOT NULL,
  "display_name" TEXT NOT NULL DEFAULT '',
  "use_count" INTEGER NOT NULL DEFAULT 1,
  "last_used_at" INTEGER NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)*1000000),
  "created_at" INTEGER NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)*1000000),
  FOREIGN KEY ("tenant_id", "mailbox_id") REFERENCES "mailboxes"("tenant_id", "id") ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS mailbox_recent_recipients_email_idx
  ON mailbox_recent_recipients (tenant_id, mailbox_id, lower(email));
