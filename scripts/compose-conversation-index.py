#!/usr/bin/env python3
"""Refresh one PostgreSQL mailbox from the current Compose deployment using read-only doveadm calls."""
import argparse
from bisect import bisect_right
import json
import re
import subprocess
import sys
import time


def command(args, payload=b""):
    # Mail headers never go on the command line or into failure logs.
    # Only these administrative CLI calls need to traverse the protected
    # maintenance directory. The web process and doveadm keep their service users.
    index_cli = (args[:3] == ["urmaild", "urmailctl", "conversation-index"] and
                 len(args) > 3 and args[3] in ("status", "stage", "sync", "prune"))
    options = ["--user", "0:0"] if index_cli else []
    proc = subprocess.run(["docker", "compose", "exec", "-T", *options, *args],
                          input=payload, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                          timeout=300, check=False)
    if proc.returncode:
        if index_cli:
            # Surface the two maintenance outcomes without echoing arbitrary stderr.
            if proc.stderr.startswith(b"urmailctl: cannot verify conversation index maintenance hold:"):
                raise RuntimeError("cannot verify conversation index maintenance hold")
            if proc.stderr.strip() == b"urmailctl: conversation index refused during backup, restore or upgrade hold":
                raise RuntimeError("conversation index refused during backup, restore or upgrade hold")
        # doveadm may include sender-controlled header contents in diagnostics.
        raise RuntimeError(f"{args[0]} {args[1]} failed (exit {proc.returncode})")
    return json.loads(proc.stdout) if proc.stdout.strip() else None


class ChangedDuringCollection(Exception):
    pass


def run_once(args):
    target = ["--tenant-id", str(args.tenant_id), "--mailbox-id", str(args.mailbox_id)]
    ctl = ["urmaild", "urmailctl", "conversation-index"]
    plan = command([*ctl, "status", *target])
    address = plan["address"]
    if not address or address.startswith("-") or any(ord(c) < 32 for c in address):
        raise RuntimeError("invalid address in authoritative mailbox plan")
    old = {f["folder"]: f for f in plan["folders"]}
    base = ["dovecot", "doveadm", "-c", "/srv/urmail/config/dovecot/dovecot.conf", "-f", "json"]

    def inventory():
        found = {}
        for r in command([*base, "mailbox", "status", "-u", address, "--",
                          "guid uidvalidity uidnext messages highestmodseq", "*"]):
            folder = r["mailbox"]
            if folder in found or not re.fullmatch(r"[0-9a-fA-F]{32}", r["guid"]):
                raise RuntimeError("invalid Dovecot folder inventory")
            found[folder] = dict(guid=r["guid"], uid_validity=int(r["uidvalidity"]),
                                 uid_next=int(r["uidnext"]), message_count=int(r["messages"]),
                                 highest_modseq=int(r["highestmodseq"]))
        if "INBOX" not in found:
            raise RuntimeError("mailbox inventory missing INBOX")
        return found

    staged = {}
    for row in plan.get("staged", []):
        key = (row["folder"], row["guid"], row["uid_validity"])
        staged.setdefault(key, []).append((row["first_uid"], row["last_uid"]))
    owner = dict(tenant_id=args.tenant_id, mailbox_id=args.mailbox_id, address=address)

    def send(mode, data):
        command([*ctl, mode, *target], json.dumps(dict(owner, **data),
                ensure_ascii=False, separators=(",", ":")).encode())

    fields = "uid hdr.date date.received.unixtime size.virtual hdr.from hdr.subject hdr.message-id hdr.references hdr.in-reply-to"

    def fetch_headers(folder, stamp, uids, inline_limit=0):
        ranges = staged.get((folder, stamp["guid"], stamp["uid_validity"]), [])
        starts = [start for start, _ in ranges]
        missing = []
        for uid in sorted(uids):
            i = bisect_right(starts, uid) - 1
            if i < 0 or uid > ranges[i][1]:
                missing.append(uid)
        inline_headers = []
        fetched = 0
        select = ["mailbox-guid", stamp["guid"]]
        for i in range(0, len(missing), 512):
            subset = ",".join(str(uid) for uid in missing[i:i+512])
            records = command([*base, "fetch", "-u", address, fields, *select, "uid", subset]) or []
            headers = []
            for r in records:
                headers.append(dict(uid=int(r["uid"]), date=r["hdr.date"],
                    arrival=int(r["date.received.unixtime"]), size=int(r["size.virtual"]),
                    sender=r["hdr.from"], subject=r["hdr.subject"], message_id=r["hdr.message-id"],
                    references=r["hdr.references"], in_reply_to=r["hdr.in-reply-to"]))
            if headers and inline_limit and len(missing) <= inline_limit:
                inline_headers.extend(headers)
            elif headers:
                send("stage", dict(folder=folder, guid=stamp["guid"],
                                   uid_validity=stamp["uid_validity"], headers=headers))
            fetched += len(records)
        return inline_headers, fetched

    first = inventory()
    folders = sorted(set(args.folder or (set(first) | set(old))))
    changes = []
    new_headers = 0
    flag_changes = 0
    for folder in folders:
        state = old.get(folder, {})
        stamp = first.get(folder)
        if not stamp and not state:
            raise RuntimeError(f"requested folder unavailable: {folder!r}")
        if stamp and all(state.get(k) == v for k, v in stamp.items()):
            continue
        change = dict(name=folder, revision=state.get("revision", 0), before=stamp,
                      after=stamp, flags=[], headers=[])
        changes.append(change)
        if not stamp:
            continue
        # A matching UIDVALIDITY and folder GUID makes old headers immutable.
        same_gen = (state.get("revision", 0) > 0 and state.get("guid") == stamp["guid"] and
                    state.get("uid_validity") == stamp["uid_validity"])
        next_uid = state["uid_next"] if same_gen else 1
        select = ["mailbox-guid", stamp["guid"]]
        delta = (same_gen and
                 all(state.get(k) == stamp[k] for k in ("uid_next", "message_count")) and
                 state["highest_modseq"] < stamp["highest_modseq"])
        if delta:
            flags = command([*base, "fetch", "-u", address, "uid flags", *select,
                             "modseq", str(state["highest_modseq"] + 1)]) or []
            change["flags"] = [dict(uid=int(r["uid"]), flags=r["flags"].split()) for r in flags]
            change["flag_delta"] = True
            flag_changes += len(flags)
            continue
        if (same_gen and stamp["uid_next"] > state["uid_next"] and
                stamp["message_count"] > state["message_count"] and
                stamp["highest_modseq"] > state["highest_modseq"]):
            new_rows = command([*base, "fetch", "-u", address, "uid flags", *select,
                                "uid", f"{state['uid_next']}:*"]) or []
            new_flags = {int(r["uid"]): r["flags"].split() for r in new_rows if int(r["uid"]) >= state["uid_next"]}
            if state["message_count"] + len(new_flags) == stamp["message_count"]:
                mod_rows = command([*base, "fetch", "-u", address, "uid flags", *select,
                                    "modseq", str(state["highest_modseq"] + 1)]) or []
                merged = {int(r["uid"]): r["flags"].split() for r in mod_rows}
                merged.update(new_flags)
                change["flags"] = [dict(uid=uid, flags=merged[uid]) for uid in sorted(merged)]
                inline_headers, fetched = fetch_headers(folder, stamp, new_flags.keys(), inline_limit=64)
                change["headers"] = inline_headers
                change["append_delta"] = True
                new_headers += fetched
                flag_changes += len(mod_rows)
                continue
        flags = command([*base, "fetch", "-u", address, "uid flags", *select, "all"]) or []
        change["flags"] = [dict(uid=int(r["uid"]), flags=r["flags"].split()) for r in flags]
        _, fetched = fetch_headers(folder, stamp, (r["uid"] for r in change["flags"] if r["uid"] >= next_uid))
        new_headers += fetched
    if changes:
        last = inventory()
        if any(first.get(folder) != last.get(folder) for folder in folders):
            raise ChangedDuringCollection("folder changed during collection; rechecking checkpointed headers")
        send("sync", dict(folders=changes))
    if plan.get("prune_required"):
        command([*ctl, "prune", *target])
    print(f"folders_checked={len(folders)} folders_updated={len(changes)} headers_fetched={new_headers} delta_flags={flag_changes}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tenant-id", type=int, required=True)
    parser.add_argument("--mailbox-id", type=int, required=True)
    parser.add_argument("--folder", action="append", help="exact folder name; default checks all folders")
    parser.add_argument("--interval", type=int, default=0, help="repeat every N seconds (default runs once)")
    args = parser.parse_args()
    if min(args.tenant_id, args.mailbox_id) < 1 or args.interval < 0:
        parser.error("invalid mailbox scope or interval")
    while True:
        try:
            for attempt in range(3):
                try:
                    run_once(args)
                    break
                except ChangedDuringCollection as exc:
                    if attempt == 2:
                        raise RuntimeError(str(exc)) from exc
        except (RuntimeError, ValueError, KeyError, subprocess.TimeoutExpired) as exc:
            print(f"conversation-index: {exc}", file=sys.stderr, flush=True)
            if not args.interval:
                return 1
        if not args.interval:
            return 0
        time.sleep(args.interval)


if __name__ == "__main__":
    sys.exit(main())
