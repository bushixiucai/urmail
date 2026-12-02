#!/usr/bin/env python3
"""Resolve and persist the install root using Compose's dotenv semantics."""

import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

ENV_FILE = Path(".env")
KEYS = ("URMAIL_DATA_ROOT", "URMAIL_DB_ENGINE", "DB_ENGINE", "URMAIL_SQLITE_PATH")
# Project only the settings the installer needs. A full model or a dump of the
# interpolation environment could contain passwords.
MODEL = "services:\n  settings:\n    image: scratch\n    environment:\n" + "".join(
    '      ' + key + ': "${' + key + ':-}"\n' for key in KEYS
)


def settings(path, env):
    if not path.exists():
        return env
    result = subprocess.run(
        ["docker", "compose", "--project-name", "urmail-install-settings",
         "--env-file", str(path.resolve()), "-f", "-", "config", "--format", "json"],
        input=MODEL, env=env, text=True, capture_output=True,
    )
    if result.returncode:
        raise ValueError("Compose could not resolve the installation environment")
    return json.loads(result.stdout)["services"]["settings"]["environment"]


def selected(explicit):
    env = os.environ.copy()
    if not env.get("URMAIL_DATA_ROOT"):
        env.pop("URMAIL_DATA_ROOT", None)
    resolved = settings(ENV_FILE, env)
    if any(resolved.get(key, "").strip().lower() not in ("", "postgres")
           for key in ("URMAIL_DB_ENGINE", "DB_ENGINE")) or resolved.get("URMAIL_SQLITE_PATH"):
        raise ValueError("new installations require PostgreSQL")
    root = Path(explicit or resolved.get("URMAIL_DATA_ROOT") or "./data").resolve()
    if any(c in str(root) for c in "\r\n"):
        raise ValueError("installation root must be a single path")
    if os.path.lexists(root / "db" / "urmail.sqlite"):
        raise ValueError("existing SQLite data root requires migration")
    return str(root)


def persist(root):
    if ENV_FILE.is_symlink() or not ENV_FILE.is_file():
        raise ValueError("expected a regular .env file")
    source = ENV_FILE.read_bytes()
    # Simple existing assignments can be replaced in place. With multiline
    # values, leave unrelated bytes intact and append the final assignment.
    lines = source.splitlines(keepends=True)
    value = root if re.fullmatch(r"[-/\w.]+", root) else '"' + root.replace(
        "\\", "\\\\").replace('"', '\\"').replace("$", "$$") + '"'
    assignment = ("URMAIL_DATA_ROOT=" + value + "\n").encode()
    single = re.compile(rb"""[ \t]*(?:export[ \t]+)?[\w.-]+[ \t]*=[ \t]*(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^'"\s].*|)[ \t]*(?:#.*)?""")
    ordinary = all(not ln.strip() or ln.lstrip().startswith(b"#") or single.fullmatch(ln.rstrip(b"\r\n")) for ln in lines)
    root_line = re.compile(rb"^[ \t]*(?:export[ \t]+)?URMAIL_DATA_ROOT[ \t]*=")
    if ordinary and any(root_line.match(ln) for ln in lines):
        output = b"".join(assignment if root_line.match(ln) else ln for ln in lines)
    elif lines and lines[-1] == assignment:
        output = source
    else:
        output = source + (b"\n" if source and not source.endswith(b"\n") else b"") + assignment
    if output == source:
        return
    with tempfile.NamedTemporaryFile(dir=ENV_FILE.parent, delete=False) as tmp:
        temp_path = Path(tmp.name)
        try:
            tmp.write(output)
            tmp.flush()
            os.fsync(tmp.fileno())
            env = {k: v for k, v in os.environ.items() if k != "URMAIL_DATA_ROOT"}
            if settings(temp_path, env).get("URMAIL_DATA_ROOT") != root:
                raise ValueError("persisted Compose data root does not match the installation target")
            os.replace(temp_path, ENV_FILE)
        finally:
            temp_path.unlink(missing_ok=True)


if __name__ == "__main__":
    try:
        if sys.argv[1] == "resolve":
            print(selected(sys.argv[2]))
        elif sys.argv[1] == "persist":
            persist(sys.argv[2])
        else:
            raise ValueError("invalid root operation")
    except (OSError, KeyError, ValueError) as err:
        sys.exit(f"installation root: {err}" if type(err) is ValueError else "installation root could not be resolved or saved")
