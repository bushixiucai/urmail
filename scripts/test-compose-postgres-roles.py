#!/usr/bin/env python3
"""Verify fresh Compose PostgreSQL role setup against an isolated PostgreSQL 16 cluster."""
from __future__ import annotations

import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
ROLES = {
    "urmail_app": "URMAIL_PG_APP_PASSWORD",
    "urmail_platform": "URMAIL_PG_PLATFORM_PASSWORD",
    "urmail_migrate": "URMAIL_PG_MIGRATE_PASSWORD",
    "urmail_dovecot": "URMAIL_PG_DOVECOT_PASSWORD",
}


def run(args, *, env=None, check=True):
    result = subprocess.run(args, env=env, text=True, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, check=False)
    if check and result.returncode:
        # Do not echo child output: startup diagnostics can contain environment details.
        raise RuntimeError(f"{Path(args[0]).name} exited {result.returncode}")
    return result


def find_pg_tool(name: str) -> str:
    path = shutil.which(name)
    if not path:
        raise RuntimeError(f"missing PostgreSQL 16 tool: {name}")
    return path


def main() -> None:
    compose = (ROOT / "compose.yaml").read_text()
    for key, role, password_key in (
        ("URMAIL_DATABASE_URL", "urmail_app", "URMAIL_PG_APP_PASSWORD"),
        ("URMAIL_DATABASE_URL_PLATFORM", "urmail_platform", "URMAIL_PG_PLATFORM_PASSWORD"),
        ("URMAIL_DATABASE_URL_MIGRATE", "urmail_migrate", "URMAIL_PG_MIGRATE_PASSWORD"),
        ("URMAIL_DATABASE_URL_DOVECOT", "urmail_dovecot", "URMAIL_PG_DOVECOT_PASSWORD"),
    ):
        expected = f"{key}: postgres://{role}:${{{password_key}}}@pg:5432/"
        if expected not in compose:
            raise RuntimeError(f"Compose URL does not map {key} to its dedicated runtime role")
    app_service = compose.split("\n  urmaild:", 1)[1].split("\n  # DKIM", 1)[0]
    if "PG_SUPERUSER_PASSWORD" in app_service or "POSTGRES_PASSWORD" in app_service:
        raise RuntimeError("cluster superuser password is exposed to urmaild")

    initdb, pg_ctl, psql, createdb = (find_pg_tool(name) for name in
                                      ("initdb", "pg_ctl", "psql", "createdb"))
    version = run([initdb, "--version"]).stdout
    if "(PostgreSQL) 16." not in version:
        raise RuntimeError("test requires PostgreSQL 16 binaries")

    with tempfile.TemporaryDirectory(prefix="urmail-compose-pg-roles-") as directory:
        base = Path(directory)
        data, socket_dir = base / "data", base / "socket"
        socket_dir.mkdir()
        superuser_password = secrets.token_hex(24)
        pwfile = base / "init-password"
        pwfile.write_text(superuser_password)
        pwfile.chmod(0o600)
        run([initdb, "-D", str(data), "-U", "urmail_admin", "--pwfile", str(pwfile),
             "--auth-local=trust", "--auth-host=scram-sha-256", "--no-instructions"])
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        log = base / "postgres.log"
        run([pg_ctl, "-D", str(data), "-l", str(log), "-o",
             f"-h 127.0.0.1 -p {port} -k {socket_dir}", "-w", "start"])
        try:
            common_env = dict(os.environ)
            common_env.update(PGHOST="127.0.0.1", PGPORT=str(port),
                              PGUSER="urmail_admin", PGPASSWORD=superuser_password,
                              PGDATABASE="urmail")
            run([createdb, "--owner=urmail_admin", "urmail"], env=common_env)
            passwords = {key: secrets.token_hex(24) for key in ROLES.values()}
            bootstrap_env = dict(common_env, POSTGRES_USER="urmail_admin", POSTGRES_DB="urmail",
                                 **passwords)
            run([psql, "--no-psqlrc", "--set", "ON_ERROR_STOP=1", "--file",
                 str(ROOT / "internal/db/bootstrap.sql")], env=bootstrap_env)
            run([str(ROOT / "compose/postgresql/02-runtime-roles.sh")], env=bootstrap_env)

            admin_sql = """
CREATE TABLE public.compose_role_rls (tenant_id text NOT NULL, payload text NOT NULL);
INSERT INTO public.compose_role_rls VALUES ('tenant-a', 'a'), ('tenant-b', 'b');
ALTER TABLE public.compose_role_rls OWNER TO urmail_platform;
ALTER TABLE public.compose_role_rls ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.compose_role_rls FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON public.compose_role_rls
  USING (tenant_id = current_setting('urmail.tenant_id', true));
GRANT SELECT ON public.compose_role_rls TO urmail_app, urmail_dovecot;
"""
            run([psql, "--no-psqlrc", "--set", "ON_ERROR_STOP=1", "--command", admin_sql],
                env=common_env)

            def as_role(role: str, sql: str) -> str:
                env = dict(os.environ, PGHOST="127.0.0.1", PGPORT=str(port), PGDATABASE="urmail",
                           PGUSER=role, PGPASSWORD=passwords[ROLES[role]])
                return run([psql, "--no-psqlrc", "--tuples-only", "--no-align", "--command", sql],
                           env=env).stdout.strip()

            expected_flags = {
                "urmail_app": "urmail_app|false|false",
                "urmail_platform": "urmail_platform|false|true",
                "urmail_migrate": "urmail_migrate|false|false",
                "urmail_dovecot": "urmail_dovecot|false|true",
            }
            for role, expected in expected_flags.items():
                actual = as_role(role, "SELECT current_user || '|' || rolsuper || '|' || rolbypassrls "
                                 "FROM pg_roles WHERE rolname = current_user")
                if actual != expected:
                    raise RuntimeError(f"{role} role flags/current_user mismatch: {actual}")

            if as_role("urmail_app", "SELECT count(*) FROM public.compose_role_rls") != "0":
                raise RuntimeError("app role did not fail closed without tenant context")
            contextual = "BEGIN; SET LOCAL urmail.tenant_id = 'tenant-a'; " \
                         "SELECT count(*) FROM public.compose_role_rls; COMMIT;"
            if "1" not in as_role("urmail_app", contextual).splitlines():
                raise RuntimeError("app role did not see only its tenant row")
            for role in ("urmail_platform", "urmail_dovecot"):
                if as_role(role, "SELECT count(*) FROM public.compose_role_rls") != "2":
                    raise RuntimeError(f"{role} role did not have expected RLS visibility")
            if as_role("urmail_migrate", "SELECT count(*) FROM public.compose_role_rls") != "0":
                raise RuntimeError("migration role bypassed tenant RLS without an explicit role switch")
            assume_output = as_role("urmail_migrate", "SET ROLE urmail_platform; "
                                    "SELECT count(*) FROM public.compose_role_rls")
            if "2" not in assume_output.splitlines():
                raise RuntimeError(f"migration role could not assume the platform owner role: {assume_output}")

            migration_env = dict(os.environ, URMAIL_TEST_REQUIRE_DATABASE="1",
                                 URMAIL_TEST_DATABASE_URL=f"postgres://urmail_migrate@127.0.0.1:{port}/urmail?sslmode=disable",
                                 PGPASSWORD=passwords[ROLES["urmail_migrate"]])
            migration_tests = [
                "TestPG16ReverseMigrationDeleteBoundaries",
                "TestPG16LiveCompositeMailboxUsageDate",
                "TestPG16LiveCompositeDeliveryQueueContexts",
                "TestPG16ReverseMigrationObjectCoverage",
                "TestPG16ReverseMigrationBooleanKeyAndDerivedObjects",
                "TestPG16ReverseMigrationValueMismatchRollsBackSequence",
                "TestPG16ReverseMigrationSequenceProgression",
                "TestPG16ReverseMigrationJSONArrayNullElements",
                "TestPG16ReverseMigrationTriggerModesPreserved",
                "TestSQLiteV8MetaMarkerValidation",
                "TestSQLiteV8AuxiliaryMigrationSuccess",
                "TestSQLiteV8SendLedgerConflictRejected",
                "TestSQLiteV8SendLedgerInvalidRequestHashRejected",
                "TestSQLiteV8ClaimedDraftJournalRejected",
                "TestSQLiteV8DraftJournalInvalidResultRejected",
            ]
            result = subprocess.run(
                ["go", "test", "-count=1", "-v", "./internal/reversemigrate", "-run",
                 "^(" + "|".join(migration_tests) + ")$"],
                cwd=ROOT, env=migration_env, check=False,
            )
            if result.returncode:
                raise RuntimeError(f"reverse migration tests as urmail_migrate exited {result.returncode}")
        finally:
            run([pg_ctl, "-D", str(data), "-m", "immediate", "-w", "stop"], check=False)

    print("PASS: PostgreSQL 16 runtime roles, current_user, RLS isolation, and migration-role execution")


if __name__ == "__main__":
    main()
