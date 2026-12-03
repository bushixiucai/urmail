-- Webmail v2 suite: mailbox MFA + app passwords, forwarding verification targets,
-- snoozes, and custom labels.

-- 1. Mailbox MFA columns and encrypted TOTP secret guard
ALTER TABLE mailboxes
  ADD COLUMN IF NOT EXISTS mfa_enabled boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS mfa_secret text,
  ADD COLUMN IF NOT EXISTS mfa_recovery_codes jsonb NOT NULL DEFAULT '[]'::jsonb,
  ADD COLUMN IF NOT EXISTS credential_version bigint NOT NULL DEFAULT 1;

CREATE TRIGGER mailbox_totp_encrypted_writes
  BEFORE INSERT OR UPDATE OF mfa_secret ON mailboxes
  FOR EACH ROW EXECUTE FUNCTION urmail_require_encrypted_totp();

-- 2. Email snooze schedules (mirrors SQLite 0001_init snoozes table)
CREATE TABLE IF NOT EXISTS snoozes (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id bigint NOT NULL,
  mailbox_id bigint NOT NULL,
  folder text NOT NULL CHECK (length(btrim(folder)) BETWEEN 1 AND 256),
  uid bigint NOT NULL CHECK (uid > 0),
  uid_validity bigint NOT NULL CHECK (uid_validity > 0),
  snooze_until timestamptz NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'waking', 'woken', 'cancelled')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (mailbox_id, uid_validity, uid),
  FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);
ALTER TABLE snoozes OWNER TO urmail_platform;
ALTER TABLE snoozes ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON snoozes
  USING (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  )
  WITH CHECK (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  );
REVOKE ALL ON snoozes FROM PUBLIC, urmail_app, urmail_dovecot;
GRANT SELECT, INSERT, UPDATE, DELETE ON snoozes TO urmail_app;

-- 3. Custom color labels (IMAP keyword: $urmail_l_<id>)
CREATE TABLE IF NOT EXISTS labels (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id bigint NOT NULL,
  mailbox_id bigint NOT NULL,
  name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 64),
  color_idx integer NOT NULL DEFAULT 0 CHECK (color_idx BETWEEN 0 AND 7),
  sort integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (mailbox_id, name),
  FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);
ALTER TABLE labels OWNER TO urmail_platform;
ALTER TABLE labels ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON labels
  USING (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  )
  WITH CHECK (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  );
REVOKE ALL ON labels FROM PUBLIC, urmail_app, urmail_dovecot;
GRANT SELECT, INSERT, UPDATE, DELETE ON labels TO urmail_app;

-- 4. Verified external auto-forwarding targets
CREATE TABLE IF NOT EXISTS mailbox_forwarding_targets (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id bigint NOT NULL,
  mailbox_id bigint NOT NULL,
  target_email text NOT NULL CHECK (length(target_email) BETWEEN 3 AND 254),
  verified_at timestamptz,
  verify_code_hash text NOT NULL DEFAULT '',
  verify_expires_at timestamptz,
  last_forwarded_at timestamptz,
  last_error text NOT NULL DEFAULT '' CHECK (length(last_error) <= 1000),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, mailbox_id, target_email),
  FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);
ALTER TABLE mailbox_forwarding_targets OWNER TO urmail_platform;
ALTER TABLE mailbox_forwarding_targets ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON mailbox_forwarding_targets
  USING (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  )
  WITH CHECK (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  );
REVOKE ALL ON mailbox_forwarding_targets FROM PUBLIC, urmail_app, urmail_dovecot;
GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox_forwarding_targets TO urmail_app;

-- 5. Revocable per-device client app passwords
CREATE TABLE IF NOT EXISTS mailbox_app_passwords (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id bigint NOT NULL,
  mailbox_id bigint NOT NULL,
  name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120),
  prefix text NOT NULL CHECK (prefix ~ '^[a-z0-9]{8,16}$'),
  password_hash text NOT NULL,
  scopes text NOT NULL DEFAULT 'mail,dav,eas',
  last_used_at timestamptz,
  expires_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (prefix),
  FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);
ALTER TABLE mailbox_app_passwords OWNER TO urmail_platform;
ALTER TABLE mailbox_app_passwords ENABLE ROW LEVEL SECURITY;
CREATE POLICY mailbox_owner ON mailbox_app_passwords
  USING (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  )
  WITH CHECK (
    tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
    AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
  );
REVOKE ALL ON mailbox_app_passwords FROM PUBLIC, urmail_app, urmail_dovecot;
GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox_app_passwords TO urmail_app;

-- 6. Dovecot MFA + App Password authentication resolver
CREATE FUNCTION urmail_dovecot_password_hash(
  p_tenant bigint,
  p_mailbox bigint,
  p_main_hash text,
  p_mfa_enabled boolean,
  p_prefix text,
  p_remote_ip text
) RETURNS text
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public AS $$
  SELECT CASE
    WHEN ap.id IS NOT NULL THEN CASE
      WHEN p_remote_ip IN ('127.0.0.1', '::1') OR 'mail' = ANY(string_to_array(ap.scopes, ','))
      THEN ap.password_hash
    END
    WHEN NOT p_mfa_enabled OR p_remote_ip IN ('127.0.0.1', '::1') THEN p_main_hash
  END
  FROM (SELECT 1) AS input
  LEFT JOIN mailbox_app_passwords ap
    ON ap.tenant_id = p_tenant
   AND ap.mailbox_id = p_mailbox
   AND ap.prefix = p_prefix
   AND ap.revoked_at IS NULL
   AND (ap.expires_at IS NULL OR ap.expires_at > now());
$$;
ALTER FUNCTION urmail_dovecot_password_hash(bigint, bigint, text, boolean, text, text) OWNER TO urmail_platform;
REVOKE ALL ON FUNCTION urmail_dovecot_password_hash(bigint, bigint, text, boolean, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION urmail_dovecot_password_hash(bigint, bigint, text, boolean, text, text) TO urmail_app, urmail_dovecot;
