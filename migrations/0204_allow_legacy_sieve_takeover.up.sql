-- Allow trusted platform/migrate roles to transition legacy_v80 -> managed
-- during explicit takeover or CLI batch migration, while still blocking
-- managed -> legacy_v80 downgrades and untrusted sieve_mode transitions.
CREATE OR REPLACE FUNCTION urmail_mailbox_sieve_mode_guard() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public AS $$
DECLARE trusted boolean;
BEGIN
 trusted:=current_setting('role',true) IN('urmail_platform','urmail_migrate')
 OR(current_setting('role',true)='none' AND pg_has_role(session_user,'urmail_platform','USAGE'));
 IF TG_OP='INSERT' THEN
  IF NEW.sieve_mode='legacy_v80' AND NOT(trusted AND urmail_migration_entitlement_allowed(NEW.tenant_id)) THEN
   RAISE EXCEPTION 'LEGACY_SIEVE_IMPORT_AUTHORITY_REQUIRED' USING ERRCODE='42501';
  END IF;
 ELSE
  IF NEW.sieve_mode IS DISTINCT FROM OLD.sieve_mode THEN
   IF NOT(trusted AND OLD.sieve_mode='legacy_v80' AND NEW.sieve_mode='managed') THEN
    RAISE EXCEPTION 'SIEVE_BACKEND_TRANSITION_REQUIRES_REVIEW' USING ERRCODE='23514';
   END IF;
  ELSIF OLD.sieve_mode='legacy_v80' AND NEW.sieve_script IS DISTINCT FROM OLD.sieve_script THEN
   RAISE EXCEPTION 'LEGACY_SIEVE_METADATA_READ_ONLY' USING ERRCODE='23514';
  END IF;
 END IF;
 RETURN NEW;
END $$;
