#!/usr/bin/env python3
"""Guard the native full backup of the urmail Compose deployment on a Linux host.

Run as root. The program reads approved simple assignments from the current
backup service EnvironmentFiles. It coordinates three site timers. check,
backup and resume use the same JSON site plan and private journal. All automated
writers and external supervisors must respect the site's exclusive maintenance
window; docker and systemd are observed throughout, not globally disabled.

Plan fields: project_dir, cli, cli_sha256, maintenance_root, spool, sqlite,
storage_root, master_key, env_files (ordered paths), db_in_urmaild,
mail_in_dovecot, postfix_spool, caddyfile, compose_files (ordered list),
compose_env_files (all Compose interpolation and service env files), caddy
(full id and image), and containers
(an object mapping each of the four service names to its full ID and image ID
under keys "id" and "image"). compose_files is the ordered union of the inputs
labelled by the four writers and Caddy. The supplemental tar also contains the
live storage_root/archive and storage_root/config trees. Native host archives
remain separate inputs. Additional active cron actions touching the site must
be reviewed and pinned by script/line SHA256 in reviewed_readonly_cron.
The native backup suffix and Compose topology artifact share one generation
stamp. The topology artifact is attached to the native manifest and uploaded
through the same encrypted, remotely verified generation. Restore staging is
limited to fixed allowlisted slots and never executes Compose.
"""
import argparse
import glob
import contextlib
import datetime as dt
import fcntl
import hashlib
import json
import os
import posixpath
from pathlib import Path
import re
import signal
import sqlite3
import stat
import subprocess
import sys
import tarfile
import tempfile
from urllib.parse import urlsplit

SERVICES = ("urmaild", "postfix", "dovecot", "urmail-signer")
LABEL = "com.docker.compose."
SYSTEMD_UNITS = (
    "urmail-backup-auto.timer urmail-backup-auto.service urmail-compose-backup.service urmail-cert-renew.timer "
    "urmail-usage-sync.timer urmail-cert-renew.service urmail-usage-sync.service "
    "urmail-prometheus.service urmail-alertmanager.service nginx.service "
    "urmaild.service postfix.service dovecot.service urmaild-agent.service"
).split() + [f"php8.{i}-fpm.service" for i in range(1, 7)]
COMPOSE_BACKUP_SERVICE = "urmail-compose-backup.service"
COMPOSE_BACKUP_TIMER = "urmail-compose-backup.timer"
PINNED_PLAN = Path("/etc/urmail/compose-backup-plan.json")
RESTORE_STAGE_ROOT = Path("/var/lib/urmail-compose-backup/restore-stage")
DEFAULT_PROJECT_DIR = os.environ.get("URMAIL_PROJECT_DIR", "/opt/urmail")
PROJECT_ENV_FILES = (".env", "urmail.env")
TOPOLOGY_TARGETS = {
    "/home/user-data/config": ("compose/config", "dir"),
    "/etc/urmail/urmaild.env": ("compose/env/urmaild", "file"),
    "/etc/urmail/agent.env": ("compose/env/agent", "file"),
    f"{DEFAULT_PROJECT_DIR}/.env": ("compose/project/env", "file"),
    f"{DEFAULT_PROJECT_DIR}/urmail.env": ("compose/project/urmail.env", "file"),
    **{f"{DEFAULT_PROJECT_DIR}/{name}": (f"compose/project/{name}", "file")
       for name in ("compose.yml", "compose.yaml", "compose.override.yml", "compose.override.yaml",
                    "compose.observability.override.yml", "compose.observability.override.yaml",
                    "docker-compose.yml", "docker-compose.yaml",
                    "docker-compose.override.yml", "docker-compose.override.yaml",
                    "docker-compose.observability.yml", "docker-compose.observability.yaml")},
}
TIMERS = ("urmail-backup-auto.timer", COMPOSE_BACKUP_TIMER, "urmail-cert-renew.timer", "urmail-usage-sync.timer")
DOCKER = ["docker", "--host", "unix:///var/run/docker.sock"]
STATE_DIR = Path("/var/lib/urmail-compose-mail-backup")
NATIVE_FLAGS = ("URMAIL_WORKERS_HELD", "URMAIL_QUARANTINED", "URMAIL_ALLOW_TEST_USER")


class Refusal(Exception):
    pass


def require(condition, message):
    if not condition:
        raise Refusal(message)


def safe_reason(error):
    if isinstance(error, OSError):
        return f"{type(error).__name__} (errno={error.errno})"
    if isinstance(error, subprocess.SubprocessError):
        return f"{type(error).__name__} (exit={getattr(error, 'returncode', None)})"
    return str(error) or type(error).__name__


def run(argv):
    result = subprocess.run(argv, text=True, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    require(result.returncode == 0, f"{Path(argv[0]).name} {argv[1]} failed (exit={result.returncode})")
    return result.stdout


def private_reference(path):
    return hashlib.sha256(os.fsencode(path)).hexdigest()[:16]


def file_hash(path):
    h = hashlib.sha256()
    with open(path, "rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def secure(path, directory=False, private=False):
    path = Path(path)
    require(path.is_absolute() and path.resolve(strict=True) == path, f"unsafe path: {path}")
    for item in [path, *path.parents]:
        s = item.stat()
        require(s.st_uid == 0 and not s.st_mode & 0o022, f"non-root-controlled path: {item}")
    s = path.stat()
    require(stat.S_ISDIR(s.st_mode) if directory else stat.S_ISREG(s.st_mode), f"wrong file type: {path}")
    if private:
        require(not s.st_mode & 0o077, f"not private to root: {path}")
    return path


def root_binary(name, expected):
    name = Path(name)
    require(name == Path("/usr/local/bin/urmailctl-current"), "expected the site's urmailctl-current")
    secure(name.parent, directory=True)
    require(name.lstat().st_uid == 0, "untrusted CLI name")
    binary = secure(name.resolve(strict=True))
    require(file_hash(binary) == expected, "native CLI digest differs from pinned binary")
    return binary


def overlap(a, b):
    return a == b or a in b.parents or b in a.parents


def check_same(host, container):
    host, container = Path(host), Path(container)
    require(host.exists() and container.exists() and host.samefile(container),
            f"host/container device and inode differ: {host} vs {container}")


def stable_file_digest(path):
    path = Path(path)
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        before = os.fstat(fd)
        require(stat.S_ISREG(before.st_mode), f"expected a regular file: {path}")
        digest = hashlib.sha256()
        with os.fdopen(os.dup(fd), "rb") as stream:
            for chunk in iter(lambda: stream.read(1024 * 1024), b""):
                digest.update(chunk)
        after = os.fstat(fd)
        current = path.stat()
        identity = lambda item: (item.st_dev, item.st_ino, item.st_size, item.st_mtime_ns, item.st_ctime_ns)
        require(identity(before) == identity(after) == identity(current),
                f"file changed while being checked: {path}")
        return before.st_size, digest.hexdigest()
    finally:
        os.close(fd)


def check_file_bytes_same(host, container):
    host, container = Path(host), Path(container)
    require(stable_file_digest(host) == stable_file_digest(container),
            f"host/container file contents differ: {host} vs {container}")


def check_readonly_bind_file(row, destination, source):
    mounts = [mount for mount in row["Mounts"] if mount.get("Destination") == destination]
    require(len(mounts) == 1, f"expected one bind mount for {destination}")
    mount = mounts[0]
    require(mount.get("Type") == "bind" and Path(mount.get("Source", "")) == Path(source)
            and not mount.get("RW") and "ro" in mount.get("Mode", "").split(","),
            f"expected a read-only bind mount for {destination}")


def current_caddy(plan):
    rows = json.loads(run(DOCKER + ["inspect", "--type", "container", plan["caddy"]["id"]]))
    require(len(rows) == 1, "cannot re-inspect the pinned Caddy container")
    row = rows[0]
    labels = row["Config"]["Labels"] or {}
    require(row["Id"] == plan["caddy"]["id"] and row["Image"] == plan["caddy"]["image"]
            and status(row) == "running" and not row["State"]["Paused"]
            and row["State"]["StartedAt"] == plan["caddy"]["started_at"]
            and labels.get(LABEL + "project") == "urmail"
            and labels.get(LABEL + "service") == "caddy",
            "pinned Caddy identity or state changed")
    return row


def verified_capture_inputs(plan, inputs):
    first = input_fingerprint(inputs)
    row = current_caddy(plan)
    check_readonly_bind_file(row, "/etc/caddy/Caddyfile", plan["caddyfile"])
    check_file_bytes_same(plan["caddyfile"], container_file(row, "/etc/caddy/Caddyfile"))
    require(first == input_fingerprint(inputs), "backup inputs changed before topology capture")
    return first


def container_file(row, path):
    path = Path(path)
    require(path.is_absolute() and ".." not in path.parts, f"invalid container path {path}")
    pid = row["State"]["Pid"]
    require(pid > 0 and row["State"]["Running"], "a container mount namespace is unavailable")
    return Path(f"/proc/{pid}/root") / path.relative_to("/")


def get_all():
    ids = run(DOCKER + ["ps", "-aq", "--no-trunc"]).splitlines()
    require(ids, "empty Docker inventory")
    return json.loads(run(DOCKER + ["inspect", "--type", "container", *ids]))


def inspect_inventory(plan, rows, roots):
    expected = plan["containers"]
    require(set(expected) == set(SERVICES), "plan must pin all four writer services")
    by_service = {}
    for row in rows:
        labels = row["Config"]["Labels"] or {}
        service = labels.get(LABEL + "service")
        if labels.get(LABEL + "project") == "urmail" and service in expected:
            require(service not in by_service, f"duplicate writer {service}")
            require(labels.get(LABEL + "project.working_dir") == plan["project_dir"]
                    and labels.get(LABEL + "oneoff", "").lower() == "false"
                    and labels.get(LABEL + "container-number") == "1", f"unexpected labels: {service}")
            require(row["Id"] == expected[service]["id"] and row["Image"] == expected[service]["image"],
                    f"container or image changed: {service}")
            require(row["HostConfig"]["RestartPolicy"]["Name"] == "unless-stopped",
                    f"unexpected restart policy: {service}")
            by_service[service] = row
            continue
        caddy = labels.get(LABEL + "project") == "urmail" and service == "caddy"
        if caddy:
            require(row["Id"] == plan["caddy"]["id"] and row["Image"] == plan["caddy"]["image"]
                    and status(row) == "running" and not row["State"]["Paused"]
                    and row["State"]["StartedAt"] == plan["caddy"]["started_at"], "Caddy identity or state changed")
        elif row.get("State", {}).get("Status") in {"exited", "created"} and (
                row.get("HostConfig", {}).get("RestartPolicy", {}).get("Name") in {"no", "", "unless-stopped"}):
            # An explicitly stopped foreign container has no open writers.
            # It is re-inspected throughout the window and on recovery.
            continue
        for mount in row["Mounts"]:
            if not mount.get("RW") or mount["Type"] not in {"bind", "volume"}:
                continue
            source = Path(mount["Source"]).resolve(strict=True)
            if caddy and (source == Path(plan["storage_root"]) / "config/caddy" or
                          source in approved_caddy_inputs(plan, row)):
                continue
            require(not any(overlap(source, root) for root in roots),
                    f"foreign writable mount on a backup input: {row['Name']} {source}")
    require(set(by_service) == set(SERVICES), "missing pinned writer")
    require(sum(r["Id"] == plan["caddy"]["id"] and (r["Config"]["Labels"] or {}).get(LABEL + "project") == "urmail"
                and (r["Config"]["Labels"] or {}).get(LABEL + "service") == "caddy" for r in rows) == 1,
            "missing pinned Caddy")
    if plan.get("db_engine", "sqlite") == "postgres":
        pg = plan.get("postgres")
        require(isinstance(pg, dict) and re.fullmatch(r"[0-9a-f]{64}", pg.get("id", "")),
                "PostgreSQL container is not pinned")
        matches = [r for r in rows if r["Id"] == pg["id"]]
        require(len(matches) == 1 and matches[0]["Image"] == pg["image"]
                and status(matches[0]) == "running" and not matches[0]["State"]["Paused"]
                and (matches[0]["Config"]["Labels"] or {}).get(LABEL + "project") == "urmail"
                and (matches[0]["Config"]["Labels"] or {}).get(LABEL + "service") == "pg"
                and matches[0]["Name"].lstrip("/") == pg["name"],
                "pinned PostgreSQL container identity or state changed")
    return by_service


def unit_info(name):
    output = subprocess.run(["systemctl", "show", "--property=LoadState,ActiveState,FragmentPath,UnitFileState,Job,MainPID",
                             "--", name], text=True, stdout=subprocess.PIPE, check=False)
    state = dict(s.split("=", 1) for s in output.stdout.splitlines() if "=" in s)
    require(output.returncode == 0 or (output.returncode == 4 and state.get("LoadState") == "not-found"),
            f"cannot inspect host unit: {name}")
    require(state.get("LoadState") in {"not-found", "loaded", "masked"} and "ActiveState" in state,
            f"unknown unit state: {name}")
    require(state.get("Job", "") in {"", "0"}, f"queued systemd job: {name}")
    return state


def units_idle(plan, allowed_timers=()):
    for name in SYSTEMD_UNITS:
        info = unit_info(name)
        if name == COMPOSE_BACKUP_SERVICE and info["ActiveState"] == "active":
            main_pid = info.get("MainPID", "0")
            if main_pid.isdigit() and int(main_pid) == os.getpid():
                continue
        if name in TIMERS and name in allowed_timers and info["ActiveState"] == "active":
            continue
        require(info["ActiveState"] in {"inactive", "failed"}, f"host unit not quiescent: {name}")


def timer_identity(info):
    path = secure(Path(info["FragmentPath"]).resolve(strict=True))
    return [info["FragmentPath"], str(path), file_hash(path), info.get("UnitFileState", "")]


def schedule_snapshot():
    result = {}
    for name in TIMERS:
        info = unit_info(name)
        if info["ActiveState"] == "active":
            require(info["LoadState"] == "loaded", f"timer not loaded: {name}")
            result[name] = timer_identity(info)
    return result


def timers(state, persist, resume=False):
    # Write intent first. A crash is reconciled against the original timer unit.
    for name, identity in state["original_timers"].items():
        info = unit_info(name)
        require(timer_identity(info) == identity, f"timer unit definition changed: {name}")
        if resume:
            if name not in state["timer_stops"]:
                continue
            if info["ActiveState"] == "inactive":
                run(["systemctl", "start", "--", name])
            else:
                require(info["ActiveState"] == "active", f"ambiguous timer state: {name}")
            require(unit_info(name)["ActiveState"] == "active", f"timer did not resume: {name}")
            state["timer_stops"].remove(name)
            persist()
        else:
            require(info["ActiveState"] == "active", f"timer changed before pause: {name}")
            state["timer_stops"].append(name)
            persist()
            run(["systemctl", "stop", "--", name])
            require(unit_info(name)["ActiveState"] == "inactive", f"timer did not stop: {name}")


def sqlite_paths(plan):
    if plan.get("db_engine", "sqlite") != "sqlite":
        return []
    db = plan["sqlite"]
    return [Path(db + suffix) for suffix in ("", "-wal", "-shm", "-journal")]


def root_paths(plan):
    paths = [*sqlite_paths(plan), Path(plan["storage_root"]) / "mail", Path(plan["postfix_spool"]),
             Path("/var/lib/urmail/archive"), Path("/var/lib/urmail/archive-spool"),
             Path("/etc/urmail"), Path(plan["master_key"]), Path("/var/lib/urmail-agent/certs"),
             Path("/etc/postfix/urmail"), Path("/etc/opendkim"), Path("/var/lib/urmail/certs"),
             Path("/etc/letsencrypt"), Path(plan["storage_root"]) / "ssl", *map(Path, supplements(plan))]
    return [p.resolve() for p in paths]


def supplements(plan):
    return list(dict.fromkeys([str(Path(plan["storage_root"]) / "archive"),
                               str(Path(plan["storage_root"]) / "config"), plan["caddyfile"],
                               *plan["compose_files"], *plan["compose_env_files"], *plan["env_files"],
                               *plan.get("config_mounts", []), *plan.get("postfix_configs", [])]))


def approved_caddy_inputs(plan, row):
    roots = set()
    for mount in row["Mounts"]:
        source = Path(mount["Source"])
        if source == Path(plan["storage_root"]) / "certs":
            roots.add(source)
        if mount.get("Destination") in {"/data", "/config"} and mount["Type"] == "volume":
            require(source.parent.parent == Path("/var/lib/docker/volumes") and source.name == "_data"
                    and source.parent.name == mount["Name"], "unrecognized Caddy Docker volume")
            roots.add(source)
    return roots


def live_config_mounts(plan, rows):
    result = set()
    site = Path(plan["storage_root"])
    project = Path(plan["project_dir"])
    for row in rows:
        for m in row["Mounts"]:
            if m.get("Type") not in {"bind", "volume"}:
                continue
            source = Path(m["Source"])
            if source.is_relative_to(project) or source in {site / "certs", site / "holds"}:
                result.add(source)
        if row["Id"] == plan["caddy"]["id"]:
            result.update(approved_caddy_inputs(plan, row))
    return sorted(map(str, result))


def mount_translation(mounts, path, reverse=False, effective_root=None):
    source, target = ("Destination", "Source") if reverse else ("Source", "Destination")
    path = Path(path)
    candidates = sorted([(len(Path(m[source]).parts), Path(m[target]) / path.relative_to(m[source]))
                         for m in mounts if m["Type"] in {"bind", "volume"} and path.is_relative_to(m[source])],
                        reverse=True)
    require(candidates, f"no backing Docker mount for {path}")
    depth = candidates[0][0]
    matches = {p for n, p in candidates if n == depth}
    if effective_root is not None:
        matches = {p for p in matches if effective_root == p or p in effective_root.parents}
    require(len(matches) == 1, f"ambiguous Docker backing mount for {path}")
    return str(matches.pop())


def dove_mail_mount(row, host_mail):
    # Use the exact config selected by the running service. Distinct in-
    # container aliases can both point at the same host mail directory.
    command = row.get("Args") or row["Config"].get("Cmd") or []
    config_args = []
    if "-c" in command:
        index = command.index("-c")
        require(index + 1 < len(command) and Path(command[index + 1]).is_absolute(), "invalid live Dovecot config")
        config_args = ["-c", command[index + 1]]
    prefix = DOCKER + ["exec", row["Id"], "doveconf", *config_args, "-h"]
    value = run(prefix + ["mail_location"]).strip()
    require(value.startswith("maildir:"), "unsupported live Dovecot mail_location")
    template = value.removeprefix("maildir:").split(":", 1)[0]
    if template.startswith(("~", "%h")):
        home = run(prefix + ["mail_home"]).strip()
        require(home.startswith("/"), "Dovecot mailbox home cannot be tied to a live mount")
        template = re.sub(r"^(?:~|%h)", lambda _:home, template)
    require(template.startswith("/"), "Dovecot mail_location has no absolute filesystem root")
    fixed = Path(template.split("%", 1)[0])
    path = mount_translation(row["Mounts"], host_mail, effective_root=fixed)
    check_same(host_mail, container_file(row, path))
    return path


def postfix_inputs(row):
    command = row.get("Args") or row["Config"].get("Cmd") or []
    config_args = []
    if "-c" in command:
        index = command.index("-c")
        require(index + 1 < len(command) and Path(command[index + 1]).is_absolute()
                and not any(char.isspace() for char in command[index + 1]), "unsupported Postfix startup config")
        config_args = ["-c", command[index + 1]]
    def setting(key):
        value = run(DOCKER + ["exec", row["Id"], "postconf", *config_args, "-h", key]).strip()
        require(value.startswith("/") and str(Path(value)) == value and ".." not in Path(value).parts
                and "\n" not in value, f"invalid active Postfix {key}")
        return Path(value)
    config = setting("config_directory")
    queue = setting("queue_directory")
    result = {}
    for key, inside in (("queue", queue), ("main", config / "main.cf"), ("master", config / "master.cf")):
        source = Path(mount_translation(row["Mounts"], inside, reverse=True))
        require(source.is_dir() if key == "queue" else source.is_file(), f"missing active Postfix {key}")
        check_same(source, container_file(row, inside))
        result[key] = str(source)
    return result


def discover(rows):
    project = DEFAULT_PROJECT_DIR
    base = "/home/user-data"
    selected = {}
    for row in rows:
        labels = row["Config"]["Labels"] or {}
        service = labels.get(LABEL + "service")
        if labels.get(LABEL + "project") == "urmail" and service in (*SERVICES, "caddy"):
            require(service not in selected and labels.get(LABEL + "project.working_dir") == project,
                    f"ambiguous site container: {service}")
            selected[service] = row
    require(set(selected) == {*SERVICES, "caddy"}, "cannot discover all site services")
    def pin(row):
        return {"id": row["Id"], "image": row["Image"]}
    base_cli = Path("/usr/local/bin/urmailctl-current")
    digest = file_hash(secure(base_cli.resolve(strict=True)))
    root_binary(base_cli, digest)
    files = [r["Config"]["Labels"][LABEL + "project.config_files"].split(",") for r in selected.values()]
    union = list(dict.fromkeys(path for ordered in sorted(files, key=len, reverse=True) for path in ordered))
    env_files = ["/etc/urmail/urmaild.env", "/etc/urmail/agent.env"]
    app = selected["urmaild"]
    app_env = dict(v.split("=", 1) for v in app["Config"]["Env"] if "=" in v)
    engine = app_env.get("URMAIL_DB_ENGINE", "").strip().lower() or app_env.get("DB_ENGINE", "").strip().lower()
    if not engine:
        engine = "postgres" if app_env.get("URMAIL_DATABASE_URL", "").startswith(("postgres://", "postgresql://")) else "sqlite"
    require(engine in {"postgres", "sqlite"}, "unsupported live database engine")
    db = base + "/db/urmail.sqlite" if engine == "sqlite" else ""
    db_in_app = (app_env.get("URMAIL_SQLITE_PATH") or mount_translation(app["Mounts"], db)) if db else ""
    postfix = postfix_inputs(selected["postfix"])
    plan = {"cli": str(base_cli), "cli_sha256": digest, "maintenance_root": "/var/lib/urmail-backup",
            "spool": "/var/backups/urmail", "storage_root": base, "db_engine": engine, "project_dir": project,
            "master_key": "/etc/urmail/master.key", "env_files": env_files,
            "compose_env_files": [project+"/"+name for name in PROJECT_ENV_FILES],
            "db_in_urmaild": db_in_app, "mail_in_dovecot": dove_mail_mount(selected["dovecot"], base + "/mail"),
            "postfix_spool": postfix["queue"], "postfix_configs": [postfix["main"], postfix["master"]],
            "caddyfile": mount_translation(selected["caddy"]["Mounts"], "/etc/caddy/Caddyfile", reverse=True),
            "compose_files": union, "containers": {s:pin(selected[s]) for s in SERVICES}, "caddy": pin(selected["caddy"])}
    if db:
        plan["sqlite"] = db
    else:
        app_db = database_identity(app_env.get("URMAIL_DATABASE_URL_MIGRATE", ""), "pg", "urmail_migrate")
        host_env = read_env_files(env_files)
        host_url = urlsplit(host_env.get("URMAIL_DATABASE_URL_MIGRATE", ""))
        require(host_url.hostname in {"127.0.0.1", "localhost", "::1"},
                "host PostgreSQL migration URL is not loopback-bound")
        host_db = database_identity(host_env.get("URMAIL_DATABASE_URL_MIGRATE", ""), expected_user="urmail_migrate")
        require(host_env.get("URMAIL_BACKUP_POSTGRES_CONTAINER"),
                "host PostgreSQL backup container is not configured")
        require(host_db == app_db,
                "host and Compose PostgreSQL backup URLs select different databases")
        selected_pg = [r for r in rows if r["Name"].lstrip("/") == host_env["URMAIL_BACKUP_POSTGRES_CONTAINER"]]
        require(len(selected_pg) == 1 and (selected_pg[0]["Config"]["Labels"] or {}).get(LABEL + "project") == "urmail"
                and (selected_pg[0]["Config"]["Labels"] or {}).get(LABEL + "service") == "pg"
                and status(selected_pg[0]) == "running" and not selected_pg[0]["State"]["Paused"],
                "configured PostgreSQL backup container is not the live urMail pg service")
        plan["postgres"] = {"id": selected_pg[0]["Id"], "image": selected_pg[0]["Image"],
                            "name": selected_pg[0]["Name"].lstrip("/")}
    plan["caddy"]["started_at"] = selected["caddy"]["State"]["StartedAt"]
    plan["config_mounts"] = live_config_mounts(plan, selected.values())
    check_compose_files(plan, selected.values())
    return plan


def check_compose_files(plan, rows):
    expected = list(dict.fromkeys(plan["compose_files"]))
    require(expected and len(expected) == len(plan["compose_files"]), "invalid Compose file list")
    actual = set()
    for row in rows:
        label = row["Config"]["Labels"].get(LABEL + "project.config_files", "")
        ordered = label.split(",")
        require(all(path in expected for path in ordered) and ordered == [p for p in expected if p in ordered],
                "unapproved Compose input or changed layer order")
        actual.update(ordered)
    require(actual == set(expected), "Compose input is absent from the running deployment")


def check_live_bindings(plan, writers):
    app, dovecot, postfix = writers["urmaild"], writers["dovecot"], writers["postfix"]
    if plan.get("db_engine", "sqlite") == "sqlite":
        check_same(plan["sqlite"], container_file(app, plan["db_in_urmaild"]))
    require(dove_mail_mount(dovecot, Path(plan["storage_root"]) / "mail") == plan["mail_in_dovecot"],
            "Dovecot mail_location changed since discovery")
    active_postfix = postfix_inputs(postfix)
    require(active_postfix["queue"] == plan["postfix_spool"] and
            [active_postfix["main"], active_postfix["master"]] == plan["postfix_configs"],
            "active Postfix queue or configuration differs from plan")
    live_root = Path(plan["storage_root"])
    check_same(live_root / "archive", container_file(app, "/var/lib/urmail"))
    check_same(live_root, container_file(app, "/srv/urmail/data-root"))


def live_lease(plan, app):
    app_env = dict(entry.split("=", 1) for entry in app["Config"]["Env"] if "=" in entry)
    location = app_env.get("URMAIL_WRITER_LEASE") or "/srv/urmail/data-root/.urmail-writer.lease"
    host = Path(plan["storage_root"]) / ".urmail-writer.lease"
    check_same(host, container_file(app, location))
    require(host.is_file() and not host.is_symlink(), "application single-writer lease is not a regular file")
    return host


@contextlib.contextmanager
def data_writer_fence(plan, original):
    # Reuse the running entrypoint's existing flock inode without changing
    # its diagnostic contents. A second app cannot start while this lock is held.
    path = Path(plan["storage_root"]) / ".urmail-writer.lease"
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        def check():
            st = os.fstat(fd)
            require([st.st_dev, st.st_ino] == original and os.path.samestat(path.stat(), st),
                    "application writer lease replaced")
        check()
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield fd, check
    finally:
        os.close(fd)


def check_paths(plan, rows, writers):
    app = writers["urmaild"]
    caddies = [row for row in rows if (row["Config"]["Labels"] or {}).get(LABEL + "project") == "urmail"
               and row["Config"]["Labels"].get(LABEL + "service") == "caddy"]
    require(len(caddies) == 1, "cannot pin the current Caddy input")
    selected = [*writers.values(), caddies[0]]
    check_compose_files(plan, selected)
    require(sorted(plan.get("config_mounts", [])) == live_config_mounts(plan, selected),
            "site configuration mounts differ from the pinned supplement")
    check_readonly_bind_file(caddies[0], "/etc/caddy/Caddyfile", plan["caddyfile"])
    # Caddy's bind-mounted file may retain an older inode after atomic host replacement.
    # Backup the host path only when its stable bytes still equal the container-visible input.
    check_file_bytes_same(plan["caddyfile"], container_file(caddies[0], "/etc/caddy/Caddyfile"))
    live_lease(plan, app)
    check_live_bindings(plan, writers)
    live_root = Path(plan["storage_root"])
    # The native host may retain a separate archive from an earlier deployment.
    # Capture both trees and verify each original identity, even if one is empty.
    for directory in ("archive", "archive-spool"):
        native = Path("/var/lib/urmail") / directory
        if os.path.lexists(native):
            require(not native.is_symlink() and native.is_dir(), f"invalid native archive input: {native}")
        current = live_root / "archive" / directory
        live = container_file(app, Path("/var/lib/urmail") / directory)
        if os.path.lexists(current) or os.path.lexists(live):
            check_same(current, live)
    for path in (Path("/etc/urmail"), Path("/var/lib/urmail-agent/certs"), live_root/"config", live_root/"archive"):
        require(path.is_dir() and not path.is_symlink(), f"required backup directory unavailable: {path}")
    require(Path(plan["master_key"]).is_file(), "native master key missing")
    app_env = dict(entry.split("=", 1) for entry in app["Config"]["Env"] if "=" in entry)
    live_engine = app_env.get("URMAIL_DB_ENGINE", "").strip().lower() or app_env.get("DB_ENGINE", "").strip().lower()
    if not live_engine:
        live_engine = "postgres" if app_env.get("URMAIL_DATABASE_URL", "").startswith(("postgres://", "postgresql://")) else "sqlite"
    require(live_engine == plan.get("db_engine", "sqlite"), "running app database engine differs from the pinned plan")
    if live_engine == "sqlite":
        effective_db = app_env.get("URMAIL_SQLITE_PATH")
        require(not effective_db or effective_db == plan["db_in_urmaild"],
                "running app's SQLite path conflicts with the plan")
        top = run(DOCKER + ["top", app["Id"], "-eo", "pid"]).splitlines()[1:]
        db = Path(plan["sqlite"])
        def holds_db(pid):
            for fd in Path("/proc", pid, "fd").iterdir():
                try:
                    if fd.samefile(db):
                        return True
                except FileNotFoundError:
                    continue
            return False
        require(any(holds_db(pid.strip()) for pid in top if pid.strip().isdigit()), "SQLite file is not open in urmaild")
    else:
        require(app_env.get("URMAIL_DATABASE_URL", "").startswith(("postgres://", "postgresql://")),
                "running PostgreSQL app has no database URL")
    project_dotenv = Path(plan["project_dir"]) / ".env"
    if project_dotenv.exists():
        require(str(project_dotenv) in plan["compose_env_files"], "project .env missing from supplement")
    for path in supplements(plan):
        require(Path(path).is_absolute() and Path(path).exists(), f"supplemental backup input unavailable: {path}")
    require(Path(plan["caddyfile"]).is_file(), "active Caddy configuration is not a file")
    for path in [*plan["env_files"], *plan["compose_files"], *plan["compose_env_files"]]:
        secure(path)
    require(tuple(plan["env_files"]) == ("/etc/urmail/urmaild.env", "/etc/urmail/agent.env"),
            "expected the production service's ordered EnvironmentFiles")
    if plan.get("db_engine", "sqlite") == "sqlite":
        db = Path(plan["sqlite"]).resolve(strict=True)
        check_live_schema(db)
    else:
        app_db = database_identity(app_env.get("URMAIL_DATABASE_URL_MIGRATE", ""), "pg", "urmail_migrate")
        host_env = env_inputs(plan)
        host_url = urlsplit(host_env.get("URMAIL_DATABASE_URL_MIGRATE", ""))
        require(host_url.hostname in {"127.0.0.1", "localhost", "::1"}
                and database_identity(host_env.get("URMAIL_DATABASE_URL_MIGRATE", ""), expected_user="urmail_migrate") == app_db,
                "host backup database does not match the live PostgreSQL database")


def check_live_schema(db):
    for suffix in ("-wal", "-shm"):
        sidecar = Path(str(db) + suffix)
        require(sidecar.is_file() and not sidecar.is_symlink(), "live WAL sidecar missing or symbolic")
    with contextlib.closing(sqlite3.connect(db.as_uri() + "?mode=ro&readonly_shm=1", uri=True)) as conn:
        conn.execute("PRAGMA query_only=ON")
        require(conn.execute("PRAGMA user_version").fetchone() == (8,), "schema 8 required")
        require(conn.execute("PRAGMA quick_check").fetchall() == [("ok",)], "SQLite quick_check failed")


def historical_upgrade_receipt(plan):
    # Native UpgradeHoldState uses upgrade.hold, not this original-unit
    # receipt. Preserve an orphan receipt in place and bind its identity to
    # the window. No backup operation consumes or removes an upgrade receipt.
    path = Path(plan["maintenance_root"]) / "upgrade_receipt.json"
    try:
        path.lstat()
    except FileNotFoundError:
        return None
    st = secure(path, private=True).stat()
    require(st.st_size <= 32768, "unexpected size of historical upgrade receipt")
    raw = path.read_bytes()
    data = json.loads(raw)
    return {"sha256": hashlib.sha256(raw).hexdigest(), "size": len(raw), "device": st.st_dev, "inode": st.st_ino,
            "version": data.get("version"), "generation": data.get("generation"), "created_at": data.get("created_at")}


def check_native_idle(plan, allowed_timers=()):
    units_idle(plan, allowed_timers)
    root = secure(plan["maintenance_root"], directory=True, private=True)
    for name in ("maintenance.json", "upgrade.hold"):
        require(not os.path.lexists(root / name), f"existing native maintenance state: {name}")
    require(not os.path.lexists("/run/urmail-stable-worker-hold.env")
            and not os.path.lexists("/var/lib/urmail-restore-quarantine")
            and not list(Path("/var/lib").glob("urmail-stable-upgrade-*.hold")), "host worker hold exists")
    for name in ("operation.lock", "maintenance.lock"):
        path = root / name
        if os.path.lexists(path):
            with secure(path).open("rb") as stream:
                fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)


def write_state(path, state):
    temp = path.with_suffix(".new")
    with temp.open("w") as f:
        json.dump(state, f, sort_keys=True)
        f.flush()
        os.fsync(f.fileno())
    os.replace(temp, path)
    sync_directory(path.parent)


def write_pinned_plan(plan, target=PINNED_PLAN):
    require(target == PINNED_PLAN, "pinned plan path is fixed")
    secure(target.parent, directory=True)
    secure(STATE_DIR.parent, directory=True)
    STATE_DIR.mkdir(mode=0o700, exist_ok=True)
    secure(STATE_DIR, directory=True, private=True)
    with (STATE_DIR / "window.lock").open("a+") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        require(not os.path.lexists(STATE_DIR / "active.json"), "active backup window prevents plan refresh")
        if os.path.lexists(target):
            secure(target, private=True)
            require(not target.is_symlink(), "pinned plan cannot be a symbolic link")
        raw = (json.dumps(plan, sort_keys=True, indent=2) + "\n").encode()
        temp = target.with_suffix(".json.new")
        fd = os.open(temp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
        try:
            os.fchmod(fd, 0o600)
            with os.fdopen(fd, "wb", closefd=False) as stream:
                stream.write(raw)
                stream.flush()
                os.fsync(fd)
        finally:
            os.close(fd)
        os.replace(temp, target)
        sync_directory(target.parent)


def sync_directory(directory):
    fd = os.open(directory, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def compose_receipt_path(plan):
    root = secure(plan["maintenance_root"], directory=True, private=True)
    return root / "compose-writers-stopped.json"


def process_start_ticks(pid):
    """Return Linux procfs field 22 so a recycled PID cannot renew a receipt."""
    raw = Path(f"/proc/{pid}/stat").read_text()
    close = raw.rfind(")")
    require(close >= 0, "coordinator process identity is unavailable")
    fields = raw[close + 1:].split()
    require(len(fields) > 19 and fields[19].isdigit(), "coordinator process identity is malformed")
    return int(fields[19])


def write_compose_receipt(plan, state, writers):
    """Publish one generation-bound proof while every pinned writer is stopped."""
    require(set(writers) == set(SERVICES), "receipt requires the complete pinned writer set")
    check_stopped(state, writers)
    path = compose_receipt_path(plan)
    require(not os.path.lexists(path), "stale Compose writers-stopped receipt exists")
    receipt = {
        "version": 1,
        "generation": state["stamp"],
        "created_at": dt.datetime.now(dt.timezone.utc).replace(microsecond=0).isoformat().replace("+00:00", "Z"),
        "coordinator_pid": os.getpid(),
        "coordinator_start_ticks": process_start_ticks(os.getpid()),
        "project": "urmail",
        "stopped_services": list(SERVICES),
    }
    raw = (json.dumps(receipt, sort_keys=True, separators=(",", ":")) + "\n").encode()
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    try:
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, "wb", closefd=False) as stream:
            stream.write(raw)
            stream.flush()
            os.fsync(fd)
        info = os.fstat(fd)
        require(stat.S_ISREG(info.st_mode) and info.st_uid == os.geteuid() and info.st_mode & 0o777 == 0o600,
                "unsafe Compose writers-stopped receipt")
    finally:
        os.close(fd)
    sync_directory(path.parent)
    return path


def remove_compose_receipt(plan, generation):
    path = compose_receipt_path(plan)
    if not os.path.lexists(path):
        return
    secure(path, private=True)
    require(not path.is_symlink(), "Compose writers-stopped receipt became a symlink")
    try:
        receipt = json.loads(path.read_text())
    except (OSError, ValueError) as error:
        raise Refusal("Compose writers-stopped receipt cannot be safely removed") from error
    require(receipt.get("version") == 1 and receipt.get("generation") == generation and
            receipt.get("project") == "urmail" and receipt.get("stopped_services") == list(SERVICES),
            "Compose writers-stopped receipt identity changed")
    path.unlink()
    sync_directory(path.parent)


def status(row):
    return row["State"]["Status"]


def ensure_still_running(rows):
    require(all(status(row) == "running" and not row["State"]["Paused"] for row in rows.values()),
            "all four pinned writers must initially be running")


def restore(state, load_rows, persist, action):
    rows = load_rows()
    pending = state.get("pending")
    if pending:
        if status(rows[pending]) == "running" and rows[pending]["State"]["StartedAt"] == state["initial"][pending]:
            state["pending"] = None
            persist()
        else:
            raise Refusal(f"ambiguous stop acknowledgement for {pending}; keep journal and reconcile the Docker event")
    for service in reversed(SERVICES):
        if service not in state["stopped"]:
            continue
        rows = load_rows()
        row = rows[service]
        if status(row) == "exited":
            require(row["State"]["FinishedAt"] == state["stopped"][service],
                    f"container changed since our stop: {service}")
            state["starting"] = service
            persist()
            action("start", row["Id"])
            row = load_rows()[service]
        else:
            require(state.get("starting") == service, f"outside start detected: {service}")
        require(status(row) == "running", f"could not verify resumed writer: {service}")
        del state["stopped"][service]
        state["starting"] = None
        persist()


def pause(state, load_rows, persist, action):
    for service in SERVICES:
        row = load_rows()[service]
        require(status(row) == "running" and row["State"]["StartedAt"] == state["initial"][service],
                f"writer changed before stop: {service}")
        state["pending"] = service
        persist()
        action("stop", row["Id"])
        row = load_rows()[service]
        require(status(row) == "exited", f"writer failed to stop: {service}")
        state["stopped"][service] = row["State"]["FinishedAt"]
        state["pending"] = None
        persist()


def check_stopped(state, rows):
    for service in SERVICES:
        row = rows[service]
        require(status(row) == "exited" and row["State"]["FinishedAt"] == state["stopped"][service],
                f"writer left quiescence during backup: {service}")


def monitored(argv, env, guard, lockfd):
    fds = lockfd if isinstance(lockfd, tuple) else (lockfd,)
    proc = subprocess.Popen(argv, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL, pass_fds=fds, start_new_session=True)
    try:
        while proc.poll() is None:
            guard()
            try:
                proc.wait(timeout=1)
            except subprocess.TimeoutExpired:
                pass
        require(proc.returncode == 0, f"{Path(argv[0]).name} exited {proc.returncode}")
        guard()
    finally:
        if proc.poll() is None:
            os.killpg(proc.pid, signal.SIGTERM)
            try:
                proc.wait(timeout=15)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait()




def read_env_files(paths):
    # A conservative subset of systemd EnvironmentFile syntax. Never interpret
    # shell code, interpolate values, or print configuration values.
    env = {}
    for path in paths:
        for line in secure(path).read_text().splitlines():
            line = line.strip()
            if not line or line.startswith(("#", ";")):
                continue
            key, sep, value = line.partition("=")
            require(sep and re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", key),
                    f"unsupported EnvironmentFile assignment in {path}")
            value = value.strip()
            if value.startswith(("'", '"')):
                require(len(value) >= 2 and value.endswith(value[0]) and value[0] not in value[1:-1],
                        f"unsupported quoting for {key}")
                value = value[1:-1]
            require("\\" not in value and "\x00" not in value, f"unsupported escaping for {key}")
            if key.startswith("URMAIL_"):
                env[key] = value
    return env


def env_inputs(plan):
    env = read_env_files(plan["env_files"])
    env["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
    env["URMAIL_ENV_FILE"] = plan["env_files"][-1]
    for key, default, want in (("URMAIL_STORAGE_ROOT", "/var/mail", plan["storage_root"]),
                               ("URMAIL_MASTER_KEY_PATH", "/etc/urmail/master.key", plan["master_key"]),
                               ("URMAIL_MAINTENANCE_ROOT", "/var/lib/urmail-backup", plan["maintenance_root"])):
        require((env.get(key) or default) == want, f"effective native backup setting differs: {key}")
    require(not env.get("URMAIL_ALLOW_TEST_USER") and
            all(env.get(k, "").lower() in {"", "0", "f", "false"} for k in NATIVE_FLAGS[:2]), "native hold exists")
    engine = plan.get("db_engine", "sqlite")
    require(engine in {"postgres", "sqlite"}, "unsupported pinned database engine")
    configured = env.get("URMAIL_DB_ENGINE", "").strip().lower() or env.get("DB_ENGINE", "").strip().lower()
    require(not configured or configured == engine, "host backup database engine conflicts with live Compose")
    if engine == "sqlite":
        require((env.get("URMAIL_SQLITE_PATH") or plan["sqlite"]) == plan["sqlite"],
                "effective SQLite path differs from live Compose")
        env["URMAIL_DB_ENGINE"] = "sqlite"
        for key in ("URMAIL_DATABASE_URL", "URMAIL_DATABASE_URL_MIGRATE", "URMAIL_DATABASE_URL_PLATFORM",
                    "URMAIL_DATABASE_URL_DOVECOT"):
            env[key] = ""
    else:
        require(env.get("URMAIL_BACKUP_POSTGRES_CONTAINER"),
                "PostgreSQL backup container is not configured in the host environment")
        require(env.get("URMAIL_DATABASE_URL_MIGRATE", "").startswith(("postgres://", "postgresql://")),
                "host PostgreSQL migration URL is not configured")
        env["URMAIL_DB_ENGINE"] = "postgres"
    return env


def database_identity(raw, expected_host=None, expected_user=None):
    parsed = urlsplit(raw)
    require(parsed.scheme in {"postgres", "postgresql"} and parsed.hostname and parsed.path.count("/") == 1,
            "PostgreSQL URL shape is invalid")
    database = parsed.path[1:]
    require(database and re.fullmatch(r"[A-Za-z0-9_]{1,63}", database), "PostgreSQL database name is invalid")
    if expected_host is not None:
        require(parsed.hostname == expected_host, "Compose PostgreSQL URL points to another service")
    if expected_user is not None:
        require(parsed.username == expected_user, "PostgreSQL URL uses an unexpected role")
    return database


def input_fingerprint(paths):
    # ctime catches a write followed by a repair of mtime. Directory ctime
    # catches short-lived files or renames between polls. tar records links.
    digest = hashlib.sha256()
    def visit(path):
        try:
            st = path.lstat()
        except FileNotFoundError:
            digest.update(os.fsencode(path) + b"\0missing\0")
            return
        digest.update(os.fsencode(path) + b"\0" + str((st.st_dev, st.st_ino, st.st_mode, st.st_size,
                                                      st.st_mtime_ns, st.st_ctime_ns)).encode() + b"\0")
        if stat.S_ISDIR(st.st_mode):
            for child in sorted(path.iterdir()):
                visit(child)
    unique = sorted(set(paths))
    for path in unique:
        if not any(parent in unique for parent in path.parents):
            visit(path)
    return digest.hexdigest()


def check_cron(plan):
    # Classify commands, not filenames/comments. A cooperating operator can
    # pin the bytes of a reviewed read-only script or schedule. No cron is
    # edited, disabled, executed, or implicitly approved here.
    allowed = plan.get("reviewed_readonly_cron", {})
    files = [Path("/etc/crontab"), *map(Path, glob.glob("/etc/cron.d/*")),
             *map(Path, glob.glob("/var/spool/cron/crontabs/*")), *map(Path, glob.glob("/etc/cron.*/?*"))]
    for path in set(files):
        if not path.is_file():
            continue
        lines = [s.strip() for s in path.read_text(errors="replace").splitlines()
                 if s.strip() and not s.lstrip().startswith("#")]
        if not any(re.search(r"(?:urmail|/home/user-data)", s, re.I) for s in lines):
            continue
        require(allowed.get(str(path)) == file_hash(secure(path)),
                f"unreviewed site cron command: {path} (decide whether its commands write protected inputs)")


def assert_no_open_writers(paths, proc_root=Path("/proc")):
    # Accept read-only support daemons. Resolve descriptors via the owning
    # process namespace as well as inode aliases of the protected host roots.
    paths = [p.resolve() for p in paths if p.exists()]
    for process in proc_root.iterdir():
        if not process.name.isdecimal() or process.name == str(os.getpid()):
            continue
        try:
            for fd in (process / "fd").iterdir():
                try:
                    target = os.readlink(fd)
                    if not target.startswith("/"):
                        continue
                    # A process's fd symlink may use its own mount-point name.
                    # stat each directory ancestor via its /proc root as well.
                    target = Path(target.removesuffix(" (deleted)"))
                    direct = any(overlap(target, root) for root in paths)
                    info = (process / "fdinfo" / fd.name).read_text()
                    flags = next(int(s.split()[1], 8) for s in info.splitlines() if s.startswith("flags:"))
                    if not flags & (os.O_WRONLY | os.O_RDWR):
                        continue
                    for ancestor in (target, *target.parents):
                        alias = process / "root" / ancestor.relative_to("/")
                        if direct or any(root.samefile(alias) for root in paths if alias.exists()):
                            raise Refusal(f"open writable backup input in PID {process.name} (ref={private_reference(target)})")
                except (FileNotFoundError, ProcessLookupError):
                    continue
        except (FileNotFoundError, ProcessLookupError):
            continue


def verify_manifest(path, stage, stamp, db_engine="sqlite"):
    data = json.loads(secure(path, private=True).read_text())
    require(data.get("scope") == "local-mail-and-metadata" and data.get("consistent_maintenance") is True,
            "native manifest scope or maintenance flag is invalid")
    db_name = f"urmail-{stamp}.dump" if db_engine == "postgres" else f"urmail-{stamp}.sqlite"
    expected = {db_name, f"urmail-mail-{stamp}.tar.gz",
                f"urmail-postfix-queue-{stamp}.tar.gz", f"urmail-config-{stamp}.tar.gz"}
    topology_name = f"urmail-topology-{stamp}.tar.gz"
    if (stage / topology_name).is_file():
        expected.add(topology_name)
    artifacts = data.get("artifacts", [])
    require(len(artifacts) == len(expected) and {a["name"] for a in artifacts} == expected,
            "native complete artifact set is invalid")
    for a in artifacts:
        f = secure(stage / a["name"], private=True)
        require(f.stat().st_size == a["size"] and file_hash(f) == a["sha256"],
                f"native artifact verification failed: {f.name}")
        if a["name"] == db_name:
            require(a.get("kind") == ("pg_dump" if db_engine == "postgres" else "sqlite-snapshot"),
                    "native database artifact kind differs from the live engine")
        if a["name"].startswith("urmail-postfix-queue-"):
            require(a.get("kind") == "postfix_queue_tar", "native Postfix queue artifact kind is invalid")
        if a["name"] == topology_name:
            require(a.get("kind") == "compose_topology_tar", "Compose topology artifact kind is invalid")
    topology_slots = [(name, slot) for name, slot in data.get("slots", {}).items()
                      if slot.get("artifact") == topology_name]
    require(topology_slots, "Compose topology artifact has no logical restore slots")
    fixed = {slot_name: (target, kind) for target, (slot_name, kind) in TOPOLOGY_TARGETS.items()}
    for slot_name, slot in topology_slots:
        require(slot_name in fixed and slot.get("target_path") == fixed[slot_name][0]
                and slot.get("archive_path") == fixed[slot_name][0].lstrip("/")
                and slot.get("kind") == fixed[slot_name][1],
                "Compose topology manifest slot is outside the fixed restore allowlist")
    checksums = secure(stage / f"urmail-{stamp}.sha256", private=True)
    expected_lines = {f"{a['sha256']}  {a['name']}" for a in artifacts}
    lines = checksums.read_text().splitlines()
    require(len(lines) == len(expected_lines) and set(lines) == expected_lines, "native checksum list differs from manifest")


def attach_topology_artifact(manifest_path, topology_path, stamp, topology_paths):
    data = json.loads(secure(manifest_path, private=True).read_text())
    expected_name = f"urmail-topology-{stamp}.tar.gz"
    require(topology_path.name == expected_name and topology_path.is_file() and not topology_path.is_symlink(),
            "topology artifact identity is invalid")
    artifacts = data.get("artifacts")
    require(isinstance(artifacts, list) and not any(a.get("name") == expected_name for a in artifacts),
            "topology artifact already appears in native manifest")
    info = topology_path.stat()
    artifacts.append({"name": expected_name, "sha256": file_hash(topology_path), "size": info.st_size,
                      "mode": stat.S_IMODE(info.st_mode), "uid": info.st_uid, "gid": info.st_gid,
                      "kind": "compose_topology_tar"})
    slots = data.setdefault("slots", {})
    require(isinstance(slots, dict), "native manifest slots are invalid")
    for target, (slot_name, kind) in topology_targets_for_paths(topology_paths).items():
        require(slot_name not in slots, "Compose topology slot already exists")
        slots[slot_name] = {"artifact": expected_name, "archive_path": target.lstrip("/"),
                            "target_path": target, "kind": kind}
    manifest_path.write_text(json.dumps(data, sort_keys=True, indent=2) + "\n")
    checksums = manifest_path.with_name(f"urmail-{stamp}.sha256")
    with checksums.open("a") as stream:
        stream.write(f"{file_hash(topology_path)}  {expected_name}\n")
    for path in (manifest_path, checksums):
        with path.open("rb") as stream:
            os.fsync(stream.fileno())


def tar_inputs(plan):
    # The native mail archive already owns archived messages. The topology
    # artifact contains only runtime configuration and Compose deployment files.
    paths = [Path(plan["storage_root"]) / "config", *map(Path, plan["compose_files"]),
             *map(Path, plan["compose_env_files"]), *map(Path, plan["env_files"])]
    for path in paths:
        require(str(path) in TOPOLOGY_TARGETS, f"topology input is outside the fixed restore allowlist: {path}")
    paths = sorted(set(paths))
    return [path for path in paths if not any(parent in paths for parent in path.parents)]


def topology_tar_command(bundle, plan, paths):
    spool = Path(plan["postfix_spool"])
    require(spool.is_absolute(), "Postfix spool path must be absolute")
    excluded = spool.relative_to("/").as_posix()
    return ["tar", "--exclude=" + excluded, "--numeric-owner", "-czf", str(bundle), "-C", "/", "--",
            *(str(path.relative_to("/")) for path in paths)]


def topology_targets_for_paths(paths):
    targets = {}
    available = {str(path) for path in paths}
    config_root = "/home/user-data/config"
    for target, (slot_name, kind) in TOPOLOGY_TARGETS.items():
        if target in available:
            # Slots are generated from this fixed table, never from manifest paths.
            targets[target] = (slot_name, kind)
        elif target.startswith(config_root + "/") and config_root in available:
            continue
    require(targets, "no fixed Compose topology targets were selected")
    return targets


def rooted_mkdir(parent_fd, name, mode=0o700):
    try:
        os.mkdir(name, mode, dir_fd=parent_fd)
    except FileExistsError:
        pass
    return os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent_fd)


def open_fixed_directory(path, create):
    require(path.is_absolute(), "fixed staging path must be absolute")
    fd = os.open("/", os.O_RDONLY | os.O_DIRECTORY)
    try:
        for part in path.parts[1:]:
            try:
                next_fd = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
            except FileNotFoundError:
                require(create, "fixed staging directory does not exist")
                next_fd = rooted_mkdir(fd, part, 0o700)
            try:
                verify_trusted_directory_fd(next_fd, f"fixed staging path component {part}")
            except Exception:
                os.close(next_fd)
                raise
            os.close(fd)
            fd = next_fd
        return fd
    except Exception:
        os.close(fd)
        raise


def verify_trusted_directory_fd(fd, label):
    info = os.fstat(fd)
    require(stat.S_ISDIR(info.st_mode) and info.st_uid == 0 and not info.st_mode & 0o022,
            f"{label} must be root-owned and not group/world writable")


def verify_private_root_fd(fd, label):
    info = os.fstat(fd)
    require(info.st_uid == 0 and stat.S_ISDIR(info.st_mode) and not info.st_mode & 0o077,
            f"{label} must be a root-owned directory with mode 0700 or stricter")


def normalized_tar_member(name, is_directory):
    require(isinstance(name, str) and name and not name.startswith("/")
            and "\\" not in name and "\x00" not in name,
            "topology member has an absolute or malformed path")
    trailing_slash = name.endswith("/")
    require(not trailing_slash or (is_directory and not name.endswith("//")),
            "topology member has an invalid trailing separator")
    raw = name[:-1] if trailing_slash else name
    parts = raw.split("/")
    require(raw and all(part not in {"", ".", ".."} for part in parts),
            "topology member has an empty, dot or parent path component")
    normalized = posixpath.normpath(raw)
    require(normalized == raw and normalized not in {"", ".", ".."}
            and not normalized.startswith("../"), "topology member path is not canonical")
    return normalized


def rooted_write(root_fd, relative, source, mode):
    parts = relative.split("/")
    require(parts and all(p not in {"", ".", ".."} for p in parts), "unsafe rooted extraction path")
    parent_fd = os.dup(root_fd)
    try:
        for part in parts[:-1]:
            child_fd = rooted_mkdir(parent_fd, part)
            os.close(parent_fd)
            parent_fd = child_fd
        fd = os.open(parts[-1], os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
                     mode & 0o700, dir_fd=parent_fd)
        try:
            with os.fdopen(fd, "wb", closefd=False) as output:
                while True:
                    block = source.read(1024 * 1024)
                    if not block:
                        break
                    output.write(block)
                output.flush()
                os.fsync(fd)
        finally:
            os.close(fd)
    finally:
        os.close(parent_fd)


def restore_stage(manifest_path, artifact_path, stage_path):
    manifest_path = secure(manifest_path, private=True)
    artifact_path = secure(artifact_path, private=True)
    stage_path = Path(stage_path)
    require(stage_path.is_absolute() and stage_path != RESTORE_STAGE_ROOT
            and stage_path.parent == RESTORE_STAGE_ROOT
            and re.fullmatch(r"[0-9]{8}T[0-9]{6}Z", stage_path.name),
            "restore stage must be a timestamped direct child of the fixed staging root")
    data = json.loads(manifest_path.read_text())
    require(data.get("version") == 3 and data.get("layout_version") == 1,
            "Compose restore staging requires a v3 layout manifest")
    name = artifact_path.name
    artifact = next((a for a in data.get("artifacts", []) if a.get("name") == name), None)
    require(artifact and artifact.get("kind") == "compose_topology_tar", "manifest does not authorize this topology artifact")
    require(artifact_path.stat().st_size == artifact.get("size") and file_hash(artifact_path) == artifact.get("sha256"),
            "topology artifact hash or size differs from manifest")
    allowed = {slot: (Path(target).relative_to("/").as_posix(), kind, target)
               for target, (slot, kind) in TOPOLOGY_TARGETS.items()}
    selected = {}
    for slot_name, slot in data.get("slots", {}).items():
        if slot.get("artifact") != name:
            continue
        require(slot_name in allowed, "unknown Compose topology slot")
        archive_path, kind, target = allowed[slot_name]
        require(slot.get("archive_path") == archive_path and slot.get("target_path") == target
                and slot.get("kind") == kind, "Compose topology slot differs from the fixed allowlist")
        selected[archive_path] = (slot_name, kind)
    require(selected, "manifest has no approved Compose topology slots")
    stage_parent_fd = open_fixed_directory(RESTORE_STAGE_ROOT, create=True)
    try:
        verify_private_root_fd(stage_parent_fd, "fixed restore staging root")
        try:
            os.mkdir(stage_path.name, 0o700, dir_fd=stage_parent_fd)
        except FileExistsError as error:
            raise Refusal("restore generation staging directory already exists") from error
        root_fd = os.open(stage_path.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=stage_parent_fd)
        verify_private_root_fd(root_fd, "restore generation staging directory")
    finally:
        os.close(stage_parent_fd)
    try:
        with tarfile.open(artifact_path, "r:gz") as archive:
            seen = set()
            for member in archive:
                member_path = normalized_tar_member(member.name, member.isdir())
                require(member_path not in seen, "duplicate topology member")
                seen.add(member_path)
                matches = [(prefix, info) for prefix, info in selected.items()
                           if member_path == prefix or member_path.startswith(prefix + "/")]
                require(len(matches) == 1, "topology member is outside the approved slots")
                prefix, (slot_name, kind) = matches[0]
                relative = member_path[len(prefix):].lstrip("/")
                if kind == "file":
                    require(not relative and member.isfile(), "Compose file slot must be one regular file")
                    relative = slot_name.replace("/", "_")
                else:
                    require(member.isdir() or (member.isfile() and relative), "config slot contains an unsupported member")
                    if not relative:
                        continue
                    relative = slot_name.replace("/", "_") + "/" + relative
                if member.isdir():
                    parent_fd = os.dup(root_fd)
                    try:
                        for part in relative.split("/"):
                            child_fd = rooted_mkdir(parent_fd, part)
                            os.close(parent_fd)
                            parent_fd = child_fd
                    finally:
                        os.close(parent_fd)
                    continue
                require(member.isfile(), "restore staging rejects links and special files")
                source = archive.extractfile(member)
                require(source is not None, "topology member has no data")
                with source:
                    rooted_write(root_fd, relative, source, member.mode)
        require(seen, "topology archive contained no restorable files")
        os.fsync(root_fd)
    except Exception:
        os.close(root_fd)
        import shutil
        shutil.rmtree(stage_path, ignore_errors=True)
        raise
    else:
        os.close(root_fd)
    return stage_path


def verify_topology(bundle, paths, metadata_roots=(), excluded_roots=()):
    # Compare member names and kinds against BOTH configuration and live archive
    # trees. GNU tar intentionally skips sockets; the service recreates them.
    expected = {}
    def visit(path):
        entry = path.lstat()
        if stat.S_ISSOCK(entry.st_mode):
            return
        member = str(path.relative_to("/"))
        expected[member] = (entry.st_mode, entry.st_uid, entry.st_gid, entry.st_size, entry.st_dev, entry.st_ino)
        if stat.S_ISDIR(entry.st_mode):
            for child in path.iterdir():
                if any(child == excluded or child.is_relative_to(excluded) for excluded in excluded_roots):
                    continue
                visit(child)
    for path in paths:
        if any(path == excluded or path.is_relative_to(excluded) for excluded in excluded_roots):
            continue
        visit(path)
    regular = {}
    with tarfile.open(bundle, "r|gz") as archive:
        for member in archive:
            record = expected.pop(member.name, None)
            require(record, f"duplicate or unplanned supplemental member (ref={private_reference(member.name)})")
            mode, uid, gid, size, device, inode = record
            require(member.mode & 0o7777 == mode & 0o7777 and (member.uid, member.gid) == (uid, gid),
                    f"metadata mismatch for supplemental member (ref={private_reference(member.name)})")
            right_kind = ((stat.S_ISDIR(mode) and member.isdir())
                          or (stat.S_ISREG(mode) and ((member.isfile() and size == member.size) or member.islnk()))
                          or (stat.S_ISLNK(mode) and member.issym())
                          or (stat.S_ISFIFO(mode) and member.isfifo())
                          or (stat.S_ISCHR(mode) and member.ischr()) or (stat.S_ISBLK(mode) and member.isblk()))
            require(right_kind, f"wrong supplemental member type or size (ref={private_reference(member.name)})")
            source = Path("/") / member.name
            if member.isfile():
                regular[member.name] = (device, inode)
                # Private queue and archived message bodies are copied by tar.
                # Verify their metadata and the whole compressed archive. Never
                # reopen or extract an individual message for verification.
                if any(source.is_relative_to(root) for root in metadata_roots):
                    continue
                original = hashlib.sha256()
                with archive.extractfile(member) as body:
                    for block in iter(lambda: body.read(1024 * 1024), b""):
                        original.update(block)
                require(original.hexdigest() == file_hash(source), f"supplemental content mismatch (ref={private_reference(member.name)})")
            elif member.islnk():
                require(regular.get(member.linkname) == (device, inode), f"wrong supplemental hardlink (ref={private_reference(member.name)})")
                regular[member.name] = (device, inode)
            elif member.issym():
                require(member.linkname == os.readlink(source), f"wrong supplemental symlink (ref={private_reference(member.name)})")
    require(not expected, "supplemental archive is missing source members")


def publish(state, plan):
    spool = secure(plan["spool"], directory=True, private=True)
    stage = spool / (".compose-" + state["stamp"])
    names = state["verified_files"]
    # The native manifest is published last. An interrupted run can have
    # either one or two links. Resume never overwrites an existing name.
    if stage.exists():
        secure(stage, directory=True, private=True)
    for name in names:
        src, dest = stage / name, spool / name
        if dest.exists():
            require(not src.exists() or dest.samefile(src), f"publication collision: {name}")
        else:
            secure(src, private=True)
            os.link(src, dest)
            sync_directory(spool)
    manifest, bundle = Path(state["native_manifest"]), Path(state["topology_archive"])
    require(file_hash(secure(manifest, private=True)) == state["native_manifest_sha256"]
            and file_hash(secure(bundle, private=True)) == state["topology_archive_sha256"],
            "published backup identity changed")
    verify_manifest(manifest, spool, state["stamp"], plan.get("db_engine", "sqlite"))
    if stage.exists():
        for name in names:
            (stage / name).unlink(missing_ok=True)
        stage.rmdir()
        sync_directory(spool)


def collect(plan, state, guard, lockfd, persist):
    spool = secure(plan["spool"], directory=True, private=True)
    stamp = state["stamp"]
    stage = spool / (".compose-" + stamp)
    stage.mkdir(mode=0o700)
    bundle = stage / f"urmail-topology-{stamp}.tar.gz"
    manifest = stage / f"urmail-{stamp}.manifest.json"
    roots = root_paths(plan)
    if plan.get("db_engine", "sqlite") == "postgres":
        return collect_postgres(plan, state, guard, lockfd, persist, roots, stage, bundle, manifest)
    db = Path(plan["sqlite"]).resolve(strict=True)
    sqlite_inputs = {p.resolve() for p in sqlite_paths(plan)}
    inputs = [path for path in roots if path not in sqlite_inputs]
    original_db = db.stat()
    assert_no_open_writers(roots)
    with contextlib.closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as observer:
        observer.execute("PRAGMA query_only=ON")
        def data_version():
            return observer.execute("PRAGMA data_version").fetchone()[0]
        first_version = data_version()
        first_inputs = verified_capture_inputs(plan, inputs)
        guard()
        with bundle.open("xb") as f:
            os.fchmod(f.fileno(), 0o600)
        topology_paths = tar_inputs(plan)
        monitored(topology_tar_command(bundle, plan, topology_paths),
                  {"PATH": env_inputs(plan)["PATH"]}, guard, lockfd)
        verify_topology(bundle, topology_paths, (Path(plan["postfix_spool"]),
                                                  Path(plan["storage_root"]) / "archive",
                                                  Path(plan["storage_root"]) / "mail"),
                        (Path(plan["postfix_spool"]),))
        cli = root_binary(plan["cli"], plan["cli_sha256"])
        # The native CLI checkpoints its input before VACUUM INTO. Even an
        # empty WAL truncate advances data_version on a separate reader. Give
        # it a page-consistent copy, keeping the live observer on the same
        # connection throughout capture so every external commit is rejected.
        with tempfile.TemporaryDirectory(dir=stage, prefix=".sqlite-input-") as isolated:
            native_input = Path(isolated) / "source.sqlite"
            with contextlib.closing(sqlite3.connect(native_input)) as replica:
                observer.backup(replica)
            env = {**env_inputs(plan), "URMAIL_SQLITE_PATH": str(native_input)}
            monitored([str(cli), "backup", "--include-mail", "--maintenance", "--stamp", stamp,
                       "--out-dir", str(stage)], env, guard, lockfd)
        require(first_inputs == input_fingerprint(inputs), "backup inputs changed while writers were stopped")
        require(os.path.samestat(original_db, Path(plan["sqlite"]).stat()), "SQLite file replaced during backup")
        require(data_version() == first_version, "a separate SQLite writer committed during backup")
        guard()
    assert_no_open_writers(roots)
    attach_topology_artifact(manifest, bundle, stamp, tar_inputs(plan))
    verify_manifest(manifest, stage, stamp, "sqlite")
    require((stage / f"urmail-{stamp}.sha256").is_file(), "native checksums missing")
    state["native_manifest"] = str(spool / manifest.name)
    state["native_manifest_sha256"] = file_hash(manifest)
    state["topology_archive"] = str(spool / bundle.name)
    state["topology_archive_sha256"] = file_hash(bundle)
    names = {bundle.name, manifest.name, f"urmail-{stamp}.sha256", f"urmail-{stamp}.sqlite",
             f"urmail-mail-{stamp}.tar.gz", f"urmail-postfix-queue-{stamp}.tar.gz",
             f"urmail-config-{stamp}.tar.gz"}
    require({x.name for x in stage.iterdir()} == names, "unrecognized files in staged backup")
    state["verified_files"] = sorted(names - {manifest.name}) + [manifest.name]
    for file in stage.iterdir():
        with file.open("rb") as stream:
            os.fsync(stream.fileno())
    sync_directory(stage)
    guard()
    persist()


def collect_postgres(plan, state, guard, lockfd, persist, roots, stage, bundle, manifest):
    stamp = state["stamp"]
    spool = secure(plan["spool"], directory=True, private=True)
    inputs = list(roots)
    first_inputs = verified_capture_inputs(plan, inputs)
    assert_no_open_writers(roots)
    env = env_inputs(plan)
    guard()
    with bundle.open("xb") as stream:
        os.fchmod(stream.fileno(), 0o600)
    topology_paths = tar_inputs(plan)
    monitored(topology_tar_command(bundle, plan, topology_paths), {"PATH": env["PATH"]}, guard, lockfd)
    verify_topology(bundle, topology_paths, excluded_roots=(Path(plan["postfix_spool"]),))
    cli = root_binary(plan["cli"], plan["cli_sha256"])

    def stable_guard():
        guard()
        require(first_inputs == input_fingerprint(inputs),
                "mail, queue or configuration inputs changed during PostgreSQL capture")

    monitored([str(cli), "backup", "--include-mail", "--maintenance", "--stamp", stamp,
               "--out-dir", str(stage)], env, stable_guard, lockfd)
    require(first_inputs == input_fingerprint(inputs), "backup inputs changed while writers were stopped")
    assert_no_open_writers(roots)
    attach_topology_artifact(manifest, bundle, stamp, topology_paths)
    verify_manifest(manifest, stage, stamp, "postgres")
    require((stage / f"urmail-{stamp}.sha256").is_file(), "native checksums missing")
    state["native_manifest"] = str(spool / manifest.name)
    state["native_manifest_sha256"] = file_hash(manifest)
    state["topology_archive"] = str(spool / bundle.name)
    state["topology_archive_sha256"] = file_hash(bundle)
    names = {bundle.name, manifest.name, f"urmail-{stamp}.sha256", f"urmail-{stamp}.dump",
             f"urmail-mail-{stamp}.tar.gz", f"urmail-postfix-queue-{stamp}.tar.gz",
             f"urmail-config-{stamp}.tar.gz"}
    require({file.name for file in stage.iterdir()} == names, "unrecognized files in staged PostgreSQL backup")
    state["verified_files"] = sorted(names - {manifest.name}) + [manifest.name]
    for file in stage.iterdir():
        with file.open("rb") as stream:
            os.fsync(stream.fileno())
    sync_directory(stage)
    guard()
    persist()


def docker_action(verb, ident):
    require(re.fullmatch(r"[0-9a-f]{64}", ident), "expected immutable container ID")
    if verb == "stop":
        run(DOCKER + ["stop", "--timeout", "60", ident])
    elif verb == "start":
        run(DOCKER + ["start", ident])
    else:
        raise Refusal("unexpected Docker operation")


def admit(plan, roots, rows, writers):
    ensure_still_running(writers)
    root_binary(plan["cli"], plan["cli_sha256"])
    env_inputs(plan)
    check_native_idle(plan, TIMERS)
    historical_upgrade_receipt(plan)
    check_cron(plan)
    check_paths(plan, rows, writers)
    spool = secure(plan["spool"], directory=True, private=True)
    require(Path(plan["postfix_spool"]).is_relative_to(Path(plan["storage_root"]) / "config"),
            "Postfix spool outside approved supplemental tree")
    require(not any(overlap(spool, root) for root in roots), "backup spool overlaps a backup input")
    for name in supplements(plan):
        path = Path(name)
        require(path.resolve(strict=True) == path, f"unresolved or symbolic supplemental path: {path}")
    for name in ("storage_root", "master_key", "postfix_spool"):
        require(Path(plan[name]).is_absolute(), f"{name} must be absolute")
    if plan.get("db_engine", "sqlite") == "sqlite":
        require(Path(plan["sqlite"]).is_absolute(), "sqlite must be absolute")


def resume_check(plan, state):
    # A killed native CLI can leave a receipt. Recover it only if it recorded
    # ZERO units and no process holds either native lock. Never restart a host
    # service to recover the surrounding Docker backup window.
    root = secure(plan["maintenance_root"], directory=True, private=True)
    receipt = root / "maintenance.json"
    allowed_timers = set(state["original_timers"]) - set(state["timer_stops"])
    if not state["stopped"] and not state.get("pending"):
        allowed_timers.update(state["original_timers"])
    if receipt.exists():
        # Hold the native operation lock while its own resume command takes
        # maintenance.lock. A second native backup cannot replace this receipt.
        with secure(root / "operation.lock").open("rb") as operation:
            fcntl.flock(operation, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with secure(root / "maintenance.lock").open("rb") as maintenance:
                fcntl.flock(maintenance, fcntl.LOCK_EX | fcntl.LOCK_NB)
                data = json.loads(secure(receipt, private=True).read_text())
                require(state.get("capture_started") and data.get("version") == 1
                        and data.get("original_active_units") == [], "host maintenance receipt requires operator review")
            units_idle(plan, allowed_timers)
            cli = root_binary(plan["cli"], plan["cli_sha256"])
            subprocess.run([cli, "backup-auto-resume"], env=env_inputs(plan), check=True)
    check_native_idle(plan, allowed_timers)



def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("operation", choices=["plan", "pin", "check", "backup", "resume", "restore-stage"])
    parser.add_argument("--plan", type=Path)
    parser.add_argument("--manifest", type=Path)
    parser.add_argument("--artifact", type=Path)
    parser.add_argument("--stage", type=Path)
    parser.add_argument("--confirm-stopped-id", help="resume only: immutable ID of an ambiguous stop independently verified as ours")
    args = parser.parse_args()
    if args.operation in {"backup", "resume"}:
        def interrupted(signum, frame):
            raise KeyboardInterrupt(f"received {signal.Signals(signum).name}")
        signal.signal(signal.SIGTERM, interrupted)
        signal.signal(signal.SIGHUP, interrupted)
    require(os.geteuid() == 0 and sys.platform == "linux", "Linux host root required")
    os.umask(0o077)
    os.environ["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
    require(not os.environ.get("DOCKER_CONTEXT"), "a Docker context override is not allowed")
    if args.operation == "restore-stage":
        require(args.manifest is not None and args.artifact is not None and args.stage is not None,
                "restore-stage requires --manifest, --artifact and --stage")
        restore_stage(args.manifest, args.artifact, args.stage)
        print(f"Verified topology artifacts extracted under fixed staging root: {args.stage}")
        print("No Compose command was run; inspect and manually apply the staged files after separate review.")
        return 0
    if args.operation == "plan":
        print(json.dumps(discover(get_all()), sort_keys=True, indent=2))
        return 0
    if args.operation == "pin":
        require(args.plan is not None and args.plan == PINNED_PLAN,
                f"pin requires the site plan path {PINNED_PLAN}")
        plan = discover(get_all())
        write_pinned_plan(plan)
        print("Pinned the current Compose backup plan.")
        return 0
    if args.operation == "resume" and not os.path.lexists(STATE_DIR / "active.json"):
        if os.path.lexists(STATE_DIR):
            secure(STATE_DIR, directory=True, private=True)
        print("No active Compose backup window needs recovery.")
        return 0
    require(args.plan is not None, "--plan is required for check, backup and resume")
    raw = secure(args.plan).read_bytes()
    plan = json.loads(raw)
    plan_digest = hashlib.sha256(raw).hexdigest()
    require(plan["project_dir"] == DEFAULT_PROJECT_DIR and plan["spool"] == "/var/backups/urmail",
            "unexpected site project or backup spool")
    roots = root_paths(plan)
    require(not any(overlap(STATE_DIR.resolve(), root) for root in roots),
            "backup state directory overlaps a backup input")
    require(STATE_DIR.resolve() != Path(plan["maintenance_root"]).resolve(), "wrapper and native lock roots must differ")
    path = STATE_DIR / "active.json"

    def inventory():
        rows = get_all()
        return rows, inspect_inventory(plan, rows, roots)

    def load_rows():
        return inventory()[1]

    if args.operation == "check":
        require(not os.path.lexists(path), "prior backup window needs resume")
        require(not os.path.lexists(compose_receipt_path(plan)), "stale Compose writers-stopped receipt exists")
        admit(plan, roots, *inventory())
        print("Eligible for a backup window; no backup or release has occurred.")
        return
    secure(STATE_DIR.parent, directory=True)
    STATE_DIR.mkdir(mode=0o700, exist_ok=True)
    secure(STATE_DIR, directory=True, private=True)
    with (STATE_DIR / "window.lock").open("a+") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.operation == "resume":
            if not os.path.lexists(path):
                print("No active Compose backup window needs recovery.")
                return 0
            state = json.loads(secure(path, private=True).read_text())
            require(state["plan_sha256"] == plan_digest, "recovery requires the original exactly pinned site plan")
        else:
            require(not path.exists(), "prior backup window needs resume")
            rows, writers = inventory()
            require(not os.path.lexists(compose_receipt_path(plan)), "stale Compose writers-stopped receipt exists")
            admit(plan, roots, rows, writers)
            stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
            require(not list(Path(plan["spool"]).glob(f"*{stamp}*")) and not (STATE_DIR / (stamp+".json")).exists(),
                    "backup generation collision")
            lease = live_lease(plan, writers["urmaild"]).stat()
            state = {"previous_upgrade_receipt": historical_upgrade_receipt(plan),
                     "writer_lease_inode": [lease.st_dev, lease.st_ino], "plan_sha256": plan_digest, "stamp": stamp, "pending": None, "stopped": {},
                     "initial": {s: r["State"]["StartedAt"] for s, r in writers.items()}, "capture_started": False,
                     "phase": "in_progress", "original_timers": schedule_snapshot(), "timer_stops": []}
        def persist():
            write_state(path, state)
        def guard():
            require(historical_upgrade_receipt(plan) == state["previous_upgrade_receipt"],
                    "historical upgrade receipt changed during capture")
            units_idle(plan)
            check_stopped(state, load_rows())
        backup_error = None
        if args.operation == "backup":
            persist()
            try:
                timers(state, persist)
                check_native_idle(plan)
                pause(state, load_rows, persist, docker_action)
                check_native_idle(plan)
                guard()
                state["capture_started"] = True
                persist()
                with data_writer_fence(plan, state["writer_lease_inode"]) as (writer_fd, check_lease):
                    def guarded_collection():
                        check_lease()
                        guard()
                    write_compose_receipt(plan, state, load_rows())
                    collect(plan, state, guarded_collection, (lock.fileno(), writer_fd), persist)
            except (Refusal, OSError, ValueError, KeyError, sqlite3.Error, tarfile.TarError, subprocess.SubprocessError, KeyboardInterrupt) as error:
                # On ordinary failures, reconcile only our recorded operations.
                # If identities/receipts are ambiguous the durable journal stays.
                backup_error = safe_reason(error)
                state.pop("verified_files", None)
                state["capture_failed"] = True
                persist()
                print(f"Backup window failed: {backup_error}", file=sys.stderr)
        else:
            if args.confirm_stopped_id:
                service = state.get("pending")
                require(service and plan["containers"][service]["id"] == args.confirm_stopped_id,
                        "confirmation does not match the durable pending stop")
                row = load_rows()[service]
                require(status(row) == "exited" and row["State"]["StartedAt"] == state["initial"][service],
                        "cannot establish identity of interrupted stop")
                state["stopped"][service] = row["State"]["FinishedAt"]
                state["pending"] = None
                persist()
        resume_check(plan, state)
        if state.get("verified_files"):
            try:
                require(historical_upgrade_receipt(plan) == state["previous_upgrade_receipt"],
                        "historical upgrade receipt changed before publication")
                publish(state, plan)
            except (Refusal, OSError, ValueError, KeyError) as error:
                # Resume service even if verification or publication failed.
                backup_error = safe_reason(error)
                print(f"Backup publication failed: {backup_error}", file=sys.stderr)
        restore(state, load_rows, persist, docker_action)
        remove_compose_receipt(plan, state["stamp"])
        timers(state, persist, resume=True)
        ensure_still_running(load_rows())
        require(not state["stopped"] and not state["timer_stops"], "window has not resumed")
        state["phase"] = "complete" if state.get("verified_files") and not backup_error else "aborted"
        persist()
        os.rename(path, STATE_DIR / (state["stamp"] + ".json"))
        sync_directory(STATE_DIR)
        if state["phase"] != "complete":
            print("Original writers resumed. This window did not produce an approved generation.", file=sys.stderr)
            return 2
        print("Verified local native manifest:", state["native_manifest"])
        print("Separate topology archive:", state["topology_archive"], state["topology_archive_sha256"])
        cli = root_binary(plan["cli"], plan["cli_sha256"])
        uploaded = subprocess.run([cli, "backup", "upload", "--manifest", state["native_manifest"],
                                   "--configured-destination"], env=env_inputs(plan), stdin=subprocess.DEVNULL,
                                  stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        require(uploaded.returncode == 0,
                f"configured offsite upload or remote verification failed (exit={uploaded.returncode})")
        print("Configured offsite generation uploaded and remotely verified.")
        return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (Refusal, OSError, ValueError, KeyError, sqlite3.Error, tarfile.TarError, subprocess.SubprocessError, KeyboardInterrupt) as exc:
        print(f"Backup stopped: {safe_reason(exc)}. If active.json exists, inspect and resume that exact window.", file=sys.stderr)
        sys.exit(1)
