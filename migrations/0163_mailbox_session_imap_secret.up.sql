ALTER TABLE mailbox_sessions ADD COLUMN IF NOT EXISTS imap_secret TEXT NOT NULL DEFAULT '';

CREATE OR REPLACE FUNCTION urmail_revoke_mailbox_sessions() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public AS $$
BEGIN
 IF TG_TABLE_NAME='mailboxes' THEN
  IF NEW.password_hash IS DISTINCT FROM OLD.password_hash OR NEW.status IS DISTINCT FROM OLD.status THEN
   UPDATE mailbox_sessions SET revoked_at=COALESCE(revoked_at,now()), imap_secret='' WHERE tenant_id=NEW.tenant_id AND mailbox_id=NEW.id;
  END IF;
 ELSIF TG_TABLE_NAME='domains' AND NEW.status IS DISTINCT FROM OLD.status THEN
  UPDATE mailbox_sessions SET revoked_at=COALESCE(revoked_at,now()), imap_secret='' WHERE tenant_id=NEW.tenant_id AND mailbox_id IN(SELECT id FROM mailboxes WHERE tenant_id=NEW.tenant_id AND domain_id=NEW.id);
 ELSIF TG_TABLE_NAME='tenants' AND NEW.status IS DISTINCT FROM OLD.status THEN
  UPDATE mailbox_sessions SET revoked_at=COALESCE(revoked_at,now()), imap_secret='' WHERE tenant_id=NEW.id;
 END IF;
 RETURN NEW;
END $$;
