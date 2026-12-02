#!/bin/sh
set -eu

validate_password() {
	name=$1
	value=$2
	case "$value" in
		????????????????????????????????????????????????) ;;
		*) echo "$name must be 48 hexadecimal characters (openssl rand -hex 24)" >&2; exit 1 ;;
	esac
	case "$value" in
		*[!0123456789abcdefABCDEF]*) echo "$name must be 48 hexadecimal characters (openssl rand -hex 24)" >&2; exit 1 ;;
	esac
}

validate_password URMAIL_PG_APP_PASSWORD "${URMAIL_PG_APP_PASSWORD:?missing runtime password}"
validate_password URMAIL_PG_PLATFORM_PASSWORD "${URMAIL_PG_PLATFORM_PASSWORD:?missing runtime password}"
validate_password URMAIL_PG_MIGRATE_PASSWORD "${URMAIL_PG_MIGRATE_PASSWORD:?missing runtime password}"
validate_password URMAIL_PG_DOVECOT_PASSWORD "${URMAIL_PG_DOVECOT_PASSWORD:?missing runtime password}"

# These roles are provisioned by 01-bootstrap.sql. Keep credentials out of SQL
# arguments and logs: psql reads passwords from its environment and quotes them
# as SQL literals while processing stdin.
psql --single-transaction --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" --set ON_ERROR_STOP=1 <<'SQL'
\getenv app_password URMAIL_PG_APP_PASSWORD
\getenv platform_password URMAIL_PG_PLATFORM_PASSWORD
\getenv migrate_password URMAIL_PG_MIGRATE_PASSWORD
\getenv dovecot_password URMAIL_PG_DOVECOT_PASSWORD
ALTER ROLE urmail_app LOGIN PASSWORD :'app_password';
ALTER ROLE urmail_platform LOGIN PASSWORD :'platform_password';
ALTER ROLE urmail_migrate LOGIN PASSWORD :'migrate_password';
ALTER ROLE urmail_dovecot LOGIN PASSWORD :'dovecot_password';
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname = 'public' AND c.relname = 'schema_migrations'
  ) THEN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_roundcube') THEN
      CREATE ROLE urmail_roundcube NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
    END IF;
    IF NOT pg_has_role('urmail_migrate', 'urmail_roundcube', 'MEMBER') THEN
      GRANT urmail_roundcube TO urmail_migrate;
    END IF;
    ALTER ROLE urmail_roundcube SET search_path = roundcube;

    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_nextcloud') THEN
      CREATE ROLE urmail_nextcloud NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
    END IF;
    IF NOT pg_has_role('urmail_migrate', 'urmail_nextcloud', 'MEMBER') THEN
      GRANT urmail_nextcloud TO urmail_migrate;
    END IF;
    ALTER ROLE urmail_nextcloud SET search_path = nextcloud;
  END IF;
END
$$;
SQL
