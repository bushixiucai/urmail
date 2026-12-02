#!/usr/bin/env python3
"""Exercise the real startup selector and shell entrypoints with synthetic data."""

import os
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


class ComposeDatabaseStartup(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.build.cleanup)
        cls.cli = Path(cls.build.name) / "urmailctl"
        subprocess.run(["go", "build", "-o", cls.cli, "./cmd/urmailctl"],
                       cwd=ROOT, check=True)

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.bin = self.directory / "bin"
        self.bin.mkdir()
        self.trace = self.directory / "trace"
        self.db = self.directory / "db" / "urmail.sqlite"
        self.config = self.directory / "config"
        self.envfile = self.config / "urmail.env"
        self.env = {
            "PATH": str(self.bin) + ":" + os.environ["PATH"],
            "REAL_CTL": str(self.cli), "TRACE": str(self.trace),
            "URMAIL_POLICY_ENABLED": "true", "URMAIL_HOLD_GUARD": "0",
            "URMAIL_WRITER_LEASE": str(self.directory / "writer.lease"),
            "URMAIL_CONFIG_DIR": str(self.config),
            "URMAIL_ENV_FILE": str(self.envfile),
        }
        self.stub("urmailctl", '''if [ "$*" = "config startup-database" ]; then exec "$REAL_CTL" "$@"; fi
printf '%s\\n' "$*" >> "$TRACE"''')
        self.stub("urmaild", """printf 'daemon %s\\n' "$URMAIL_DB_ENGINE" >> "$TRACE" """)
        self.stub("flock", "exit 0")
        self.stub("id", "echo 5000")

    def stub(self, name, script):
        path = self.bin / name
        path.write_text("#!/bin/sh\nset -eu\n" + script + "\n")
        path.chmod(0o755)

    def start(self, success=False, **values):
        result = subprocess.run(["sh", ROOT / "docker-entrypoint.sh", "urmaild"],
                                cwd=self.directory, env=self.env | values,
                                text=True, capture_output=True)
        self.assertEqual(result.returncode == 0, success, result.stdout + result.stderr)
        if not success:
            self.assertFalse(self.trace.exists(), "migration or daemon ran after refusal")
            self.assertFalse((self.config / "master.key").exists())
        return result

    def test_fresh_missing_postgres_and_new_sqlite_refused(self):
        self.start()
        self.start(URMAIL_DB_ENGINE="sqlite", URMAIL_SQLITE_PATH=str(self.db))
        self.start(URMAIL_DATABASE_URL="postgres://app@pg/db")
        self.start(URMAIL_DATABASE_URL="postgres://app@pg/db",
                   URMAIL_DATABASE_URL_PLATFORM="postgres://platform@pg/db")
        self.assertFalse(self.db.parent.exists())
        self.assertFalse(self.config.exists())

    def test_empty_or_old_sqlite_preserved(self):
        self.db.parent.mkdir()
        self.db.touch()
        self.start(URMAIL_SQLITE_PATH=str(self.db))
        self.assertEqual(self.db.read_bytes(), b"")
        subprocess.run(["sqlite3", self.db, "PRAGMA user_version=7"], check=True)
        original = self.db.read_bytes()
        self.start(URMAIL_SQLITE_PATH=str(self.db))
        self.assertEqual(self.db.read_bytes(), original)
        self.assertEqual(list(self.db.parent.iterdir()), [self.db])

    def test_legacy_env_file_and_explicit_development_migration(self):
        self.config.mkdir()
        self.envfile.write_text(f"DB_ENGINE=sqlite\nURMAIL_SQLITE_PATH={self.db}\n")
        subprocess.run([self.cli, "sqlite", "migrate", "up"], check=True,
                       env=self.env | {"URMAIL_SQLITE_PATH": str(self.db)}, capture_output=True)
        original = self.db.read_bytes()
        self.start(success=True)
        self.assertEqual(self.trace.read_text(), "daemon sqlite\n")
        self.assertEqual(self.db.read_bytes(), original)
        self.assertFalse((self.config / "master.key").exists())

    def test_postgres_and_conflicts(self):
        pg = {"URMAIL_DB_ENGINE": "postgres", "URMAIL_DATABASE_URL": "postgres://app@pg/db",
              "URMAIL_DATABASE_URL_PLATFORM": "postgres://platform@pg/db",
              "URMAIL_DATABASE_URL_MIGRATE": "postgres://migrate@pg/db"}
        self.start(**pg, DB_ENGINE="sqlite")
        self.start(**pg, URMAIL_SQLITE_PATH=str(self.db))
        self.start(DB_ENGINE="sqlite", URMAIL_SQLITE_PATH=str(self.db),
                   URMAIL_DATABASE_URL_DOVECOT="postgres://dovecot@pg/db")
        self.assertFalse(self.db.parent.exists())
        self.start(success=True, **pg)
        self.assertEqual(self.trace.read_text(), "migrate up\ndaemon postgres\n")

    def test_install_dry_run_redacts_and_rejects_old_root(self):
        self.stub("uname", "echo Linux")
        self.stub("docker", '''case "$1" in version) echo 27.0;; compose) echo 2.29.0;; *) exit 1;; esac''')
        self.stub("realpath", 'echo "$2"')
        self.stub("ss", "exit 0")
        self.stub("dig", "exit 0")
        self.stub("curl", "exit 1")
        secret = "synthetic-DoNotPrint"
        keyfile = self.directory / "fixture-password"
        keyfile.write_text(secret)
        command = ["bash", ROOT / "install.sh", "--data-root", str(self.directory),
                   "--domain", "example.test", "--dry-run"]
        for args, source in [(["--pg-password", secret], "flag"),
                             (["--pg-password-file", str(keyfile)], "file"), ([], "generated")]:
            run = subprocess.run(command + args, cwd=self.directory, env=self.env,
                                 text=True, capture_output=True)
            log = run.stdout + run.stderr
            self.assertEqual(run.returncode, 0, log.replace(secret, "[redacted]"))
            self.assertNotIn(secret, log)
            self.assertIn("PG password source: " + source, log)
        self.db.parent.mkdir()
        self.db.touch()
        refused = subprocess.run(command, cwd=self.directory, env=self.env,
                                 text=True, capture_output=True)
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("existing SQLite data root requires migration", refused.stderr)
        self.assertFalse((self.directory / ".env").exists())


if __name__ == "__main__":
    unittest.main()
