#!/usr/bin/env python3
"""Seed or reconcile synthetic mail inside the network-isolated native acceptance container."""
import datetime
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
from types import SimpleNamespace


def seed():
    root = Path("/tmp/native-mail-runtime")
    with (root / "users").open("a") as users:
        for user in ("scale", "observer"):
            users.write(f"{user}@example.test:{{PLAIN}}isolated-fixture-password\n")
    for user in ("scale", "observer"):
        for suffix in ("", ".Sent"):
            mailbox = root / "mail" / user / "Maildir" / suffix
            for part in ("cur", "new", "tmp"):
                (mailbox / part).mkdir(parents=True, exist_ok=True)
        for directory, _, _ in os.walk(root / "mail" / user):
            os.chown(directory, 2000, 2000)
    os.setgid(2000)
    os.setuid(2000)
    base = root / "mail/scale/Maildir"
    for i in range(1, 37925):
        c = i if i <= 16000 else 16001 + (i - 16001) % 4000 if i <= 32000 else 20001
        destination = base / ".Sent" if i == 37924 else base
        subject = "Independent alert" if i <= 16000 else f"Topic {c}"
        date = datetime.datetime(2020, 1, 1, tzinfo=datetime.timezone.utc) + datetime.timedelta(seconds=i)
        sent = f"Date: {date:%a, %d %b %Y %H:%M:%S %z}\r\n" if (i % 5 and c % 17) or c == 20001 else ""
        parent = c if c <= 20000 else 32001
        reference = f"In-Reply-To: <msg-{parent}@case.test>\r\n" if c > 16000 and i != parent else ""
        data = (f"From: Probe <probe@case.test>\r\nTo: scale@example.test\r\nSubject: {subject}\r\n"
                f"Message-ID: <msg-{i}@case.test>\r\n{sent}{reference}\r\nSynthetic example {i}.\r\n")
        (destination / "new" / f"1700000000.M{i:08d}P100.case").write_bytes(data.encode())


def collect():
    # In this harness both daemons run inside the same private container.
    # Only translate the Compose transport and config path; run the real
    # collector and urmailctl, preserving the protocol and publication logic.
    spec = importlib.util.spec_from_file_location("collector", "/tmp/compose-conversation-index.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    os.environ["URMAIL_DATABASE_URL"] = os.environ["URMAIL_DATABASE_URL_PLATFORM"]
    os.environ["URMAIL_MYHOSTNAME"] = "box.example.test"

    def command(args, payload=None):
        command_line = (["doveadm", "-c", "/tmp/native-mail-runtime/dovecot.conf", *args[4:]]
                        if args[0] == "dovecot" else ["/tmp/urmailctl", *args[2:]])
        output = subprocess.run(command_line, input=payload, stdout=subprocess.PIPE,
                                check=True, timeout=300).stdout
        return json.loads(output) if output.strip() else None

    module.command = command
    module.run_once(SimpleNamespace(tenant_id=1, mailbox_id=1, folder=["INBOX", "Sent"]))


if __name__ == "__main__":
    if sys.argv[1:] == ["seed"]:
        seed()
    elif sys.argv[1:] == ["collect"]:
        collect()
    else:
        raise SystemExit("expected seed or collect")
