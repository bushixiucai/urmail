package db

import (
	"fmt"
	"strconv"
	"strings"
)

// FilterRestoreTOC preserves target bootstrap-owned infrastructure. Table and
// column ACLs remain in the archive; dropping ACLs would reopen private tables.
func FilterRestoreTOC(input string) (string, error) {
	lines := strings.Split(input, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") {
			continue
		}
		id, rest, ok := strings.Cut(trimmed, ";")
		if !ok {
			return "", fmt.Errorf("invalid restore object list")
		}
		if _, err := strconv.ParseUint(id, 10, 64); err != nil {
			return "", fmt.Errorf("invalid restore object identifier")
		}
		fields := strings.Fields(rest)
		if len(fields) < 3 {
			return "", fmt.Errorf("invalid restore object descriptor")
		}
		body := fields[2:]
		skip := false
		if len(body) >= 3 && body[0] == "EXTENSION" {
			if body[1] != "-" || body[2] != "pg_trgm" {
				return "", fmt.Errorf("restore extension requires explicit target provisioning")
			}
			skip = true
		}
		if len(body) >= 4 && (body[0] == "COMMENT" || body[0] == "ACL") && body[1] == "-" && body[2] == "EXTENSION" {
			if body[3] != "pg_trgm" {
				return "", fmt.Errorf("restore extension metadata is unsupported")
			}
			skip = true
		}
		if len(body) >= 3 && body[0] == "SCHEMA" && body[1] == "-" && body[2] == "public" {
			skip = true
		}
		if len(body) >= 4 && (body[0] == "COMMENT" || body[0] == "ACL") && body[1] == "-" && body[2] == "SCHEMA" && body[3] == "public" {
			skip = true
		}
		if skip {
			lines[i] = "; preserved target bootstrap: " + line
		}
	}
	return strings.Join(lines, "\n"), nil
}

// RestoreSQLPrefix starts the same transaction that receives the archive SQL.
// It removes newer application objects as well as old ones, while retaining
// superuser-owned extension members and target schema/default boundaries.
// No user-supplied text is interpolated into this maintenance program.
const RestoreSQLPrefix = `BEGIN;
SET LOCAL ROLE urmail_migrate;
DO $restore$
DECLARE
 r record;
 managed_names constant text[] := ARRAY['identity','provisioning','mailbox','messaging','ai','compliance',
   'integration','ops','mailserver','workspace','urmail_app_access_0213_rollback',
   'urmail_notifications_0214_rollback','urmail_ai_0215_rollback','urmail_plugin_events_0217_rollback'];
 other_namespaces oid[];
 other_objects pg_catalog.pg_depend[];
 other_constraints oid[];
BEGIN
 -- An installation can contain local views or constraints that depend on the
 -- application. Abort the transaction if CASCADE would remove one of them.
 SELECT ARRAY(SELECT oid FROM pg_namespace WHERE nspname !~ '^pg_'
   AND nspname NOT IN ('information_schema','public','roundcube','nextcloud')
   AND nspname <> ALL(managed_names)) INTO other_namespaces;
 SELECT ARRAY(SELECT d FROM pg_depend d WHERE d.refclassid='pg_namespace'::regclass
   AND d.refobjid=ANY(other_namespaces)) INTO other_objects;
 SELECT ARRAY(SELECT oid FROM pg_constraint WHERE connamespace=ANY(other_namespaces)) INTO other_constraints;
 IF EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN('r','p','v','m','S') AND c.relowner NOT IN('urmail_migrate'::regrole,'urmail_platform'::regrole) AND NOT EXISTS(SELECT 1 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid=c.oid AND d.deptype='e')) THEN RAISE EXCEPTION 'RESTORE_TARGET_HAS_UNMANAGED_OBJECTS';END IF;
 FOR r IN SELECT c.relname,c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN('r','p','v','m','S') AND NOT EXISTS(SELECT 1 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid=c.oid AND d.deptype='e') ORDER BY CASE WHEN c.relkind='S' THEN 1 ELSE 0 END LOOP
 EXECUTE format('DROP %s IF EXISTS public.%I CASCADE',CASE r.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'S' THEN 'SEQUENCE' ELSE 'TABLE' END,r.relname);
 END LOOP;
 LOOP
 SELECT p.proname,p.prokind,pg_get_function_identity_arguments(p.oid) AS arguments INTO r FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public' AND NOT EXISTS(SELECT 1 FROM pg_depend d WHERE d.classid='pg_proc'::regclass AND d.objid=p.oid AND d.deptype='e') LIMIT 1;
 EXIT WHEN NOT FOUND;
 IF NOT EXISTS(SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public' AND p.proname=r.proname AND p.proowner IN('urmail_migrate'::regrole,'urmail_platform'::regrole)) THEN RAISE EXCEPTION 'RESTORE_TARGET_HAS_UNMANAGED_ROUTINES';END IF;
 EXECUTE format('DROP %s public.%I(%s) CASCADE',CASE r.prokind WHEN 'p' THEN 'PROCEDURE' WHEN 'a' THEN 'AGGREGATE' ELSE 'FUNCTION' END,r.proname,r.arguments);
 END LOOP;
 -- Each of these namespaces is created by urMail migrations. Replace its
 -- objects atomically when restoring onto an initialized target, including
 -- v5 state temporarily archived on a v4 rollback. Keep other namespaces.
 FOR r IN SELECT n.oid, n.nspname, o.rolname FROM pg_namespace n
   JOIN pg_roles o ON o.oid=n.nspowner
   WHERE n.nspname=ANY(managed_names)
 LOOP
   IF r.rolname NOT IN ('urmail_migrate','urmail_platform')
     OR EXISTS (SELECT 1 FROM pg_class c WHERE c.relnamespace=r.oid
         AND c.relowner NOT IN ('urmail_migrate'::regrole,'urmail_platform'::regrole))
     OR EXISTS (SELECT 1 FROM pg_proc p WHERE p.pronamespace=r.oid
         AND p.proowner NOT IN ('urmail_migrate'::regrole,'urmail_platform'::regrole))
     OR EXISTS (SELECT 1 FROM pg_extension e WHERE e.extnamespace=r.oid)
   THEN RAISE EXCEPTION 'RESTORE_TARGET_HAS_UNMANAGED_SCHEMA: %', r.nspname;
   END IF;
   EXECUTE format('DROP SCHEMA %I CASCADE',r.nspname);
 END LOOP;
 IF EXISTS(
  SELECT 1 FROM pg_namespace n
  JOIN pg_roles o ON o.oid=n.nspowner
  WHERE (n.nspname='roundcube' AND o.rolname NOT IN('urmail_migrate','urmail_roundcube'))
     OR (n.nspname='nextcloud' AND o.rolname NOT IN('urmail_migrate','urmail_nextcloud'))
 ) THEN RAISE EXCEPTION 'RESTORE_TARGET_HAS_UNMANAGED_SERVICE_SCHEMA';END IF;
 DROP SCHEMA IF EXISTS roundcube CASCADE;
 DROP SCHEMA IF EXISTS nextcloud CASCADE;
 IF EXISTS (SELECT 1 FROM unnest(other_objects) original WHERE NOT EXISTS (
   SELECT 1 FROM pg_depend current WHERE current.classid=original.classid AND current.objid=original.objid
     AND current.refclassid=original.refclassid AND current.refobjid=original.refobjid))
 OR EXISTS (SELECT 1 FROM unnest(other_constraints) original(oid) WHERE NOT EXISTS (
   SELECT 1 FROM pg_constraint c WHERE c.oid=original.oid))
 THEN RAISE EXCEPTION 'RESTORE_TARGET_HAS_UNMANAGED_DEPENDENTS'; END IF;
END $restore$;
ALTER DEFAULT PRIVILEGES FOR ROLE urmail_migrate IN SCHEMA public REVOKE ALL ON TABLES FROM PUBLIC,urmail_app,urmail_dovecot;
ALTER DEFAULT PRIVILEGES FOR ROLE urmail_migrate IN SCHEMA public REVOKE ALL ON SEQUENCES FROM PUBLIC,urmail_app,urmail_dovecot;
DO $restore_rc$ BEGIN
 IF EXISTS(SELECT 1 FROM pg_roles WHERE rolname='urmail_roundcube') THEN
  EXECUTE 'ALTER DEFAULT PRIVILEGES FOR ROLE urmail_migrate IN SCHEMA public REVOKE ALL ON TABLES FROM urmail_roundcube';
  EXECUTE 'ALTER DEFAULT PRIVILEGES FOR ROLE urmail_migrate IN SCHEMA public REVOKE ALL ON SEQUENCES FROM urmail_roundcube';
 END IF;
END $restore_rc$;
`
