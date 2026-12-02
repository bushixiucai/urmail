#!/usr/bin/env python3
"""Offline regression tests for the Compose native backup window."""
import contextlib
import copy
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

SPEC = importlib.util.spec_from_file_location("compose_backup", Path(__file__).with_name("compose-mail-backup.py"))
backup = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(backup)


def trusted(path, **unused):
    return Path(path)


class ComposeBackupTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.caddy_dir = self.root / "config/caddy"
        self.caddy_dir.mkdir(parents=True)
        self.plan = {"project_dir": "/root/p4-cutover/checkout", "storage_root": str(self.root), "containers": {},
                     "compose_files": ["/primary.yml", "/override.yml", "/observability.yml"]}
        self.rows = []
        for i, name in enumerate((*backup.SERVICES, "caddy"), 1):
            pin = {"id": str(i) * 64, "image": "sha256:" + str(i)*64}
            if name == "caddy":
                self.plan["caddy"] = {**pin, "started_at":"original"}
            else:
                self.plan["containers"][name] = pin
            files = self.plan["compose_files"] if name in {"urmaild", "caddy"} else self.plan["compose_files"][:2]
            self.rows.append({"Id": pin["id"], "Image": pin["image"], "Name": name,
                              "Config": {"Labels": {
                                  backup.LABEL + "project": "urmail", backup.LABEL + "service": name,
                                  backup.LABEL + "project.working_dir": self.plan["project_dir"],
                                  backup.LABEL + "project.config_files": ",".join(files),
                                  backup.LABEL + "oneoff": "False", backup.LABEL + "container-number": "1"}},
                              "HostConfig": {"RestartPolicy": {"Name": "unless-stopped"}},
                              "Mounts": [], "State": {"Status": "running", "StartedAt": "original",
                                                     "FinishedAt": "", "Paused": False}})
        self.writers = {r["Name"]:r for r in self.rows[:4]}
        self.state = {"stopped": {}, "pending": None, "initial": dict.fromkeys(backup.SERVICES, "original")}

    def inspect(self):
        return backup.inspect_inventory(self.plan, self.rows, [self.root / "config"])

    def test_mixed_compose_layers_and_pinned_caddy(self):
        self.rows[-1]["Mounts"] = [{"Source": str(self.caddy_dir), "Type": "bind", "RW": True}]
        self.assertEqual(set(self.inspect()), set(backup.SERVICES))
        backup.check_compose_files(self.plan, self.rows)
        self.rows[1]["Config"]["Labels"][backup.LABEL+"project.config_files"] = "/override.yml,/primary.yml"
        with self.assertRaises(backup.Refusal):
            backup.check_compose_files(self.plan, self.rows)
        self.rows[-1]["Image"] = "replaced"
        with self.assertRaises(backup.Refusal):
            self.inspect()

    def test_reject_competing_writer_wrong_image_project_or_replica(self):
        foreign = {"Id":"foreign", "Name":"other", "Config":{"Labels":{}},
                   "Mounts":[{"Source":str(self.root/"config"),"Type":"bind","RW":True}]}
        self.rows.append(foreign)
        with self.assertRaises(backup.Refusal):
            self.inspect()
        foreign["Mounts"][0]["RW"] = False
        self.inspect()
        self.rows.append(copy.deepcopy(self.rows[0]))
        with self.assertRaises(backup.Refusal):
            self.inspect()
        self.rows.pop()
        self.rows[0]["Image"] = "different"
        with self.assertRaises(backup.Refusal):
            self.inspect()
        self.rows[0]["Config"]["Labels"][backup.LABEL+"project"] = "unrelated"
        with self.assertRaises(backup.Refusal):
            self.inspect()

    def test_pause_guard_and_recover_partial_window_by_immutable_id(self):
        calls = []
        def act(verb, ident):
            calls.append((verb, ident))
            row = next(r for r in self.rows if r["Id"] == ident)
            if row["Name"] == "dovecot":
                raise OSError("stop never reached Docker")
            row["State"].update(Status="exited" if verb == "stop" else "running", FinishedAt="ours")
        with self.assertRaises(OSError):
            backup.pause(self.state, lambda:self.writers, lambda:None, act)
        self.assertEqual(self.state["pending"], "dovecot")
        self.assertEqual(set(self.state["stopped"]), {"postfix", "urmaild"})
        backup.restore(self.state, lambda:self.writers, lambda:None, act)
        self.assertEqual([i for (v,i) in calls if v=="start"], [self.rows[1]["Id"], self.rows[0]["Id"]])
        self.assertEqual(self.state["stopped"], {})

    def test_ambiguous_stop_or_external_restart_is_not_claimed(self):
        self.state["pending"] = "urmaild"
        self.rows[0]["State"]["Status"] = "exited"
        with self.assertRaisesRegex(backup.Refusal, "ambiguous"):
            backup.restore(self.state, lambda:self.writers, lambda:None, lambda *a:self.fail())
        self.state["pending"] = None
        self.state["stopped"]["urmaild"] = "original-stop"
        self.rows[0]["State"]["FinishedAt"] = "externally-restarted-and-stopped"
        with self.assertRaisesRegex(backup.Refusal, "changed since"):
            backup.restore(self.state, lambda:self.writers, lambda:None, lambda *a:self.fail())
        with self.assertRaisesRegex(backup.Refusal, "left quiescence"):
            backup.check_stopped(self.state, self.writers)

    def test_restore_only_active_named_timers(self):
        names = backup.TIMERS
        current = {name: {"LoadState":"loaded", "ActiveState":"active" if name != names[1] else "inactive"}
                   for name in names}
        calls = []
        def change(argv):
            calls.append((argv[1],argv[-1]))
            current[argv[-1]]["ActiveState"] = "active" if argv[1]=="start" else "inactive"
        with patch.object(backup,"unit_info",side_effect=lambda n:current[n]), \
                patch.object(backup,"timer_identity",return_value=["pinned"]), patch.object(backup,"run",side_effect=change):
            state = {"original_timers":backup.schedule_snapshot(), "timer_stops":[]}
            backup.timers(state, lambda:None)
            backup.timers(state, lambda:None, resume=True)
        self.assertEqual(calls,[("stop",names[0]),("stop",names[2]),("start",names[0]),("start",names[2])])
        self.assertEqual(state["timer_stops"], [])

    def test_legacy_receipt_is_blocked_before_stopping(self):
        (self.root/"maintenance.json").write_text('{"original_active_units":["postfix.service"]}')
        plan = {"maintenance_root": str(self.root)}
        with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"units_idle"):
            with self.assertRaisesRegex(backup.Refusal,"existing native maintenance"):
                backup.check_native_idle(plan)

    def test_historical_upgrade_receipt_is_evidence_and_active_hold_still_blocks(self):
        path = self.root/"upgrade_receipt.json"
        raw = b'{"version":2,"generation":160,"created_at":"2026-11-27T01:51:00Z"}'
        path.write_bytes(raw)
        plan = {"maintenance_root":str(self.root)}
        with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"units_idle"):
            previous = backup.historical_upgrade_receipt(plan)
            backup.check_native_idle(plan)
            self.assertEqual((previous["generation"],previous["sha256"]),(160,backup.file_hash(path)))
            self.assertEqual(path.read_bytes(),raw)
            path.write_bytes(raw+b"\n")
            self.assertNotEqual(backup.historical_upgrade_receipt(plan),previous)
            (self.root/"upgrade.hold").touch()
            with self.assertRaisesRegex(backup.Refusal,"upgrade.hold"):
                backup.check_native_idle(plan)

    def test_single_engine_env_and_no_shell(self):
        app, agent = self.root/"app.env", self.root/"agent.env"
        app.write_text("URMAIL_SQLITE_PATH=/live/db\nURMAIL_STORAGE_ROOT=/live\nURMAIL_DATABASE_URL=legacy\n")
        agent.write_text("URMAIL_EXAMPLE='$(id)'\nURMAIL_WORKERS_HELD=0\n")
        plan = {"env_files":[str(app),str(agent)],"master_key":"/etc/urmail/master.key","sqlite":"/live/db",
                "maintenance_root":"/var/lib/urmail-backup","storage_root":"/live"}
        with patch.object(backup,"secure",side_effect=trusted):
            env = backup.env_inputs(plan)
            self.assertEqual((env["URMAIL_DB_ENGINE"],env["URMAIL_DATABASE_URL"],env["URMAIL_EXAMPLE"]),
                             ("sqlite","","$(id)"))
            app.write_text(app.read_text()+"URMAIL_DB_ENGINE=postgres\n")
            with self.assertRaises(backup.Refusal):
                backup.env_inputs(plan)

    def test_named_paths_require_device_inode(self):
        first, second = self.root/"first", self.root/"second"
        first.write_text("same")
        second.write_text("same")
        with self.assertRaises(backup.Refusal):
            backup.check_same(first, second)
        second.unlink()
        os.link(first, second)
        backup.check_same(first, second)

    def test_supplement_enumerates_native_separate_current_archives_and_detects_missing_member(self):
        current = self.root/"archive"
        current.mkdir()
        (current/"body").write_text("message")
        (self.caddy_dir/"Caddyfile").write_text("example.test")
        paths = [current, self.root/"config"]
        archive = self.root/"bundle.tar.gz"
        with tarfile.open(archive, "w:gz") as tar:
            for path in paths:
                tar.add(path,arcname=str(path.relative_to("/")))
        backup.verify_topology(archive, paths)
        before = backup.input_fingerprint(paths)
        (current/"new-message").touch()
        self.assertNotEqual(before,backup.input_fingerprint(paths))
        with self.assertRaisesRegex(backup.Refusal,"missing source members"):
            backup.verify_topology(archive, paths)

    def test_topology_rejects_same_size_content_and_wrong_link_target(self):
        real = self.root/"file"
        real.write_bytes(b"one")
        link = self.root/"link"
        link.symlink_to("file")
        archive = self.root/"bundle.tar.gz"
        with tarfile.open(archive,"w:gz") as output:
            for path in (real,link):
                output.add(path,arcname=str(path.relative_to("/")))
        real.write_bytes(b"two")
        with self.assertRaisesRegex(backup.Refusal,"content mismatch"):
            backup.verify_topology(archive,[real,link])
        real.write_bytes(b"one")
        link.unlink()
        link.symlink_to("else")
        with self.assertRaisesRegex(backup.Refusal,"wrong supplemental symlink"):
            backup.verify_topology(archive,[real,link])

    def test_private_queue_data_is_not_extracted_or_reopened(self):
        queue = self.root/"queue"
        queue.mkdir()
        message = queue/"pending"
        message.write_bytes(b"synthetic")
        archive = self.root/"bundle.tar.gz"
        with tarfile.open(archive,"w:gz") as output:
            output.add(queue,arcname=str(queue.relative_to("/")))
        with patch.object(backup,"file_hash",side_effect=AssertionError("opened queue contents")), \
                patch.object(tarfile.TarFile,"extractfile",side_effect=AssertionError("extracted a queue entry")):
            backup.verify_topology(archive,[queue],(queue,))

    def test_local_publication_resumes_and_revalidates_hashes(self):
        stamp = "20261202T000000Z"
        stage = self.root/(".compose-"+stamp)
        stage.mkdir()
        artifacts = []
        for name in [f"urmail-{stamp}.sqlite",f"urmail-config-{stamp}.tar.gz",f"urmail-mail-{stamp}.tar.gz"]:
            path = stage/name
            path.write_bytes(name.encode())
            artifacts.append({"name":name,"size":path.stat().st_size,"sha256":backup.file_hash(path)})
        manifest = stage/f"urmail-{stamp}.manifest.json"
        manifest.write_text(json.dumps({"scope":"local-mail-and-metadata","consistent_maintenance":True,"artifacts":artifacts}))
        checksums = stage/f"urmail-{stamp}.sha256"
        checksums.write_text("".join(a["sha256"]+"  "+a["name"]+"\n" for a in artifacts))
        topology = stage/f"urmail-topology-{stamp}.tar.gz"
        topology.write_bytes(b"bundle")
        state = {"stamp":stamp,"verified_files":[a["name"] for a in artifacts]+[topology.name,checksums.name,manifest.name],
                 "topology_archive":str(self.root/topology.name),"topology_archive_sha256":backup.file_hash(topology),
                 "native_manifest":str(self.root/manifest.name),"native_manifest_sha256":backup.file_hash(manifest)}
        os.link(stage/artifacts[0]["name"],self.root/artifacts[0]["name"])
        with patch.object(backup,"secure",side_effect=trusted):
            backup.publish(state,{"spool":str(self.root)})
            backup.publish(state,{"spool":str(self.root)})
            self.assertFalse(stage.exists())
            (self.root/artifacts[0]["name"]).write_text("changed")
            with self.assertRaises(backup.Refusal):
                backup.publish(state,{"spool":str(self.root)})

    def test_live_bindings_choose_dovecot_mail_location_and_separate_postfix_spool(self):
        mail, spool, archive = (self.root/n for n in ("mail","config/spool","archive"))
        for path in (mail,spool,archive):
            path.mkdir(parents=True,exist_ok=True)
        db = self.root/"db.sqlite"
        db.touch()
        self.plan.update(sqlite=str(db),db_in_urmaild="/live/db",mail_in_dovecot="/var/mail/mail",postfix_spool=str(spool))
        dovecot = self.writers["dovecot"]
        dovecot["Args"] = ["-F","-c","/etc/dovecot/current.conf"]
        dovecot["Mounts"] = [{"Source":str(mail),"Destination":dest,"Type":"bind"}
                             for dest in ("/var/mail/mail","/srv/urmail/data/mail")]
        postfix = self.writers["postfix"]
        custom = self.root/"config/postfix"
        custom.mkdir()
        main, master = custom/"main.cf", custom/"master.cf"
        main.touch()
        master.touch()
        self.plan["postfix_configs"] = [str(main),str(master)]
        postfix["Args"] = ["postfix","-c","/active/postfix","start-fg"]
        postfix["Mounts"] = [{"Source":str(custom),"Destination":"/active/postfix","Type":"bind"},
                             {"Source":str(spool),"Destination":"/alternate/queue","Type":"bind"}]
        namespaces = {
            "urmaild":{"/live/db":db,"/var/lib/urmail":archive,"/srv/urmail/data-root":self.root},
            "dovecot":{"/var/mail/mail":mail,"/srv/urmail/data/mail":mail},
            "postfix":{"/alternate/queue":spool,"/active/postfix/main.cf":main,"/active/postfix/master.cf":master}}
        def loc(row, path):
            return namespaces[row["Name"]][str(path)]
        outputs = {"mail_location":"maildir:/var/mail/mail/%d/%n","config_directory":"/active/postfix",
                   "queue_directory":"/alternate/queue"}
        with patch.object(backup,"container_file",side_effect=loc), patch.object(
                backup,"run",side_effect=lambda cmd: outputs[cmd[-1]]+"\n") as run:
            backup.check_live_bindings(self.plan, self.writers)
            self.assertEqual(run.call_args_list[0].args[0][-4:], ["-c","/etc/dovecot/current.conf","-h","mail_location"])
            self.assertEqual(run.call_args_list[2].args[0][-4:], ["-c","/active/postfix","-h","queue_directory"])
            outputs["queue_directory"] = "/uncovered/queue"
            with self.assertRaisesRegex(backup.Refusal,"no backing Docker mount"):
                backup.check_live_bindings(self.plan, self.writers)
            outputs["queue_directory"] = "/alternate/queue"
            namespaces["dovecot"]["/var/mail/mail"] = spool
            with self.assertRaisesRegex(backup.Refusal,"device and inode"):
                backup.check_live_bindings(self.plan, self.writers)

    def test_live_schema_reader_preserves_existing_wal_bytes(self):
        db = self.root/"live.sqlite"
        writer = sqlite3.connect(db)
        self.addCleanup(writer.close)
        writer.execute("pragma journal_mode=wal")
        writer.execute("pragma user_version=8")
        writer.execute("create table entry(id integer primary key)")
        writer.commit()
        paths = [db, Path(str(db)+"-shm"), Path(str(db)+"-wal")]
        # Establish SQLite's valid read-mark for the current writer. Production
        # already has an open serving connection; the reader must not modify it.
        writer.execute("select count(*) from entry").fetchone()
        snapshot = [backup.file_hash(path) for path in paths]
        check = ("import importlib.util,pathlib,sys;"
                 "s=importlib.util.spec_from_file_location('b',sys.argv[1]);"
                 "m=importlib.util.module_from_spec(s);s.loader.exec_module(m);"
                 "m.check_live_schema(pathlib.Path(sys.argv[2]))")
        subprocess.run([sys.executable,"-B","-c",check,backup.__file__,str(db)],check=True)
        self.assertEqual([backup.file_hash(path) for path in paths],snapshot)

    def test_collect_real_sqlite_tar_and_concurrent_writer_rejection(self):
        db = self.root/"db.sqlite"
        writer = sqlite3.connect(db)
        self.addCleanup(writer.close)
        writer.execute("pragma journal_mode=wal")
        writer.execute("create table sample (id integer)")
        writer.execute("insert into sample values(42)")
        writer.commit()
        site = self.root/"site"
        site.mkdir()
        (site/"Caddyfile").write_text("example.test")
        spool = self.root/"spool"
        spool.mkdir()
        plan = {"sqlite":str(db),"spool":str(spool),"cli":"/fixture/cmd","cli_sha256":"pin",
                "postfix_spool":str(self.root/"queue"),"storage_root":str(self.root)}
        current = self.root/"control"
        current.touch()
        concurrent = False
        def execute(argv, env, guard, lockfd):
            if argv[0] == "tar":
                subprocess.run(argv,check=True,stdout=subprocess.DEVNULL)
            else:
                self.assertEqual(argv[:4], ["/fixture/cmd","backup","--include-mail","--maintenance"])
                stamp, stage = argv[5], Path(argv[7])
                artifacts = []
                snapshot = stage/f"urmail-{stamp}.sqlite"
                native_input = Path(env["URMAIL_SQLITE_PATH"])
                self.assertNotEqual(native_input, db)
                self.assertEqual(native_input.parent.stat().st_mode & 0o777, 0o700)
                with contextlib.closing(sqlite3.connect(native_input)) as native:
                    self.assertEqual(native.execute("select id from sample").fetchall(), [(42,)])
                    native.execute("pragma journal_mode=wal")
                    native.execute("pragma wal_checkpoint(truncate)").fetchone()
                    native.execute("vacuum into ?", (str(snapshot),))
                for suffix in ("mail","config"):
                    (stage/f"urmail-{suffix}-{stamp}.tar.gz").write_bytes(suffix.encode())
                for path in stage.iterdir():
                    if path.is_file() and "topology" not in path.name:
                        artifacts.append({"name":path.name,"size":path.stat().st_size,"sha256":backup.file_hash(path)})
                (stage/f"urmail-{stamp}.sha256").write_text("".join(a["sha256"]+"  "+a["name"]+"\n" for a in artifacts))
                (stage/f"urmail-{stamp}.manifest.json").write_text(json.dumps({
                    "scope":"local-mail-and-metadata","consistent_maintenance":True,"artifacts":artifacts}))
                if concurrent:
                    writer.execute("insert into sample values(1)")
                    writer.commit()
        with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"root_binary",return_value="/fixture/cmd"), \
                patch.object(backup,"assert_no_open_writers"), patch.object(backup,"env_inputs",return_value={"PATH":"/bin"}), \
                patch.object(backup,"root_paths",return_value=[db, site]), patch.object(backup,"tar_inputs",return_value=[site]), \
                patch.object(backup,"monitored",side_effect=execute):
            state = {"stamp":"20261202T000000Z"}
            with current.open() as lease:
                backup.collect(plan,state,lambda:None,lease.fileno(),lambda:None)
                self.assertTrue(state["verified_files"][-1].endswith(".manifest.json"))
                backup.publish(state,plan)
                self.assertTrue(Path(state["native_manifest"]).is_file())
                concurrent = True
                bad = {"stamp":"20261202T000001Z"}
                with self.assertRaisesRegex(backup.Refusal,"separate SQLite writer"):
                    backup.collect(plan,bad,lambda:None,lease.fileno(),lambda:None)
                self.assertNotIn("verified_files",bad)
                self.assertFalse((spool/"urmail-20261202T000001Z.manifest.json").exists())

    def test_single_writer_flock_blocks_new_owner_and_rejects_replaced_inode(self):
        path = self.root/".urmail-writer.lease"
        path.write_text("existing diagnostic metadata")
        original = [path.stat().st_dev,path.stat().st_ino]
        with backup.data_writer_fence(self.plan,original) as (_, check):
            with path.open("rb") as competitor:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(competitor, fcntl.LOCK_EX|fcntl.LOCK_NB)
            check()
            path.rename(self.root/"original-lease")
            path.touch()
            with self.assertRaisesRegex(backup.Refusal,"lease replaced"):
                check()
        with self.assertRaisesRegex(backup.Refusal,"lease replaced"):
            with backup.data_writer_fence(self.plan,original):
                self.fail()

    def test_monitored_signal_reaps_child_and_releases_window(self):
        with (self.root/"window.lock").open("wb") as lock:
            def interrupted():
                raise KeyboardInterrupt("received SIGTERM")
            with self.assertRaises(KeyboardInterrupt):
                backup.monitored([sys.executable,"-c","import time;time.sleep(30)"],
                                 {"PATH":"/bin"},interrupted,lock.fileno())

    def test_persist_replaces_journal_after_fsync(self):
        path = self.root/"active.json"
        backup.write_state(path, {"phase":"in_progress","stopped":{}})
        backup.write_state(path, {"phase":"complete","stopped":{}})
        self.assertEqual(json.loads(path.read_text())["phase"], "complete")
        self.assertFalse(path.with_suffix(".new").exists())


if __name__ == "__main__":
    unittest.main()
