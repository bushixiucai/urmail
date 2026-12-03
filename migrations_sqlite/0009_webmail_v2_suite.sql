-- Webmail v2 suite: mailbox MFA columns, forwarding verification targets, and app passwords.
ALTER TABLE "mailboxes" ADD COLUMN "mfa_enabled" INTEGER NOT NULL DEFAULT 0;
ALTER TABLE "mailboxes" ADD COLUMN "mfa_secret" TEXT;
ALTER TABLE "mailboxes" ADD COLUMN "mfa_recovery_codes" TEXT NOT NULL DEFAULT '[]';
ALTER TABLE "mailboxes" ADD COLUMN "credential_version" INTEGER NOT NULL DEFAULT 1;

CREATE TABLE IF NOT EXISTS "mailbox_forwarding_targets" (
  "id" INTEGER PRIMARY KEY,
  "tenant_id" INTEGER NOT NULL,
  "mailbox_id" INTEGER NOT NULL,
  "target_email" TEXT NOT NULL,
  "verified_at" INTEGER,
  "verify_code_hash" TEXT NOT NULL DEFAULT '',
  "verify_expires_at" INTEGER,
  "last_forwarded_at" INTEGER,
  "last_error" TEXT NOT NULL DEFAULT '',
  "created_at" INTEGER NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)*1000000),
  "updated_at" INTEGER NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)*1000000),
  UNIQUE ("tenant_id", "mailbox_id", "target_email"),
  FOREIGN KEY ("tenant_id", "mailbox_id") REFERENCES "mailboxes"("tenant_id", "id") ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS "mailbox_app_passwords" (
  "id" INTEGER PRIMARY KEY,
  "tenant_id" INTEGER NOT NULL,
  "mailbox_id" INTEGER NOT NULL,
  "name" TEXT NOT NULL,
  "prefix" TEXT NOT NULL,
  "password_hash" TEXT NOT NULL,
  "scopes" TEXT NOT NULL DEFAULT 'mail,dav,eas',
  "last_used_at" INTEGER,
  "expires_at" INTEGER,
  "revoked_at" INTEGER,
  "created_at" INTEGER NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)*1000000),
  UNIQUE ("prefix"),
  FOREIGN KEY ("tenant_id", "mailbox_id") REFERENCES "mailboxes"("tenant_id", "id") ON DELETE CASCADE
);
