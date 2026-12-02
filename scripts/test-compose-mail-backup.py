#!/usr/bin/env python3
"""Offline regression tests for the Compose native backup window."""
import contextlib
import copy
import fcntl
import importlib.util
import io
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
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

    def test_generation_bound_compose_receipt_covers_all_stopped_writers(self):
        plan = {"maintenance_root": str(self.root)}
        state = {"stamp": "20261202T110000Z", "stopped": {}, "initial": {}}
        rows = {}
        for index, service in enumerate(backup.SERVICES, 1):
            finished = f"2026-12-02T11:00:0{index}Z"
            state["stopped"][service] = finished
            rows[service] = {"State": {"Status": "exited", "FinishedAt": finished}}
        with patch.object(backup, "secure", side_effect=trusted), \
                patch.object(backup, "process_start_ticks", return_value=424242):
            path = backup.write_compose_receipt(plan, state, rows)
            receipt = json.loads(path.read_text())
            self.assertEqual(receipt["generation"], state["stamp"])
            self.assertEqual(receipt["coordinator_pid"], os.getpid())
            self.assertEqual(receipt["coordinator_start_ticks"], 424242)
            self.assertEqual(receipt["project"], "urmail")
            self.assertEqual(set(receipt["stopped_services"]), set(backup.SERVICES))
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            backup.remove_compose_receipt(plan, state["stamp"])
            self.assertFalse(path.exists())

    def test_compose_receipt_rejects_missing_writer_and_changed_generation(self):
        plan = {"maintenance_root": str(self.root)}
        state = {"stamp": "20261202T110001Z", "stopped": {}, "initial": {}}
        rows = {}
        for index, service in enumerate(backup.SERVICES, 1):
            finished = f"2026-12-02T11:00:0{index}Z"
            state["stopped"][service] = finished
            rows[service] = {"State": {"Status": "exited", "FinishedAt": finished}}
        with patch.object(backup, "secure", side_effect=trusted), \
                patch.object(backup, "process_start_ticks", return_value=424242):
            with self.assertRaisesRegex(backup.Refusal, "complete pinned writer set"):
                backup.write_compose_receipt(plan, state, {key: rows[key] for key in backup.SERVICES[:-1]})
            path = backup.write_compose_receipt(plan, state, rows)
            receipt = json.loads(path.read_text())
            receipt["generation"] = "20261202T110002Z"
            path.write_text(json.dumps(receipt))
            with self.assertRaisesRegex(backup.Refusal, "identity changed"):
                backup.remove_compose_receipt(plan, state["stamp"])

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
        backup.check_file_bytes_same(first, second)
        second.write_text("changed")
        with self.assertRaisesRegex(backup.Refusal, "contents differ"):
            backup.check_file_bytes_same(first, second)
        row = {"Mounts":[{"Type":"bind", "Source":str(first), "Destination":"/etc/caddy/Caddyfile",
                          "RW":False, "Mode":"ro"}]}
        backup.check_readonly_bind_file(row, "/etc/caddy/Caddyfile", first)
        row["Mounts"][0]["RW"] = True
        with self.assertRaisesRegex(backup.Refusal, "read-only bind mount"):
            backup.check_readonly_bind_file(row, "/etc/caddy/Caddyfile", first)
        second.unlink()
        os.link(first, second)
        backup.check_same(first, second)

    def test_caddyfile_replacement_after_input_fingerprint_is_rejected(self):
        host, mounted = self.root/"Caddyfile", self.root/"mounted-Caddyfile"
        host.write_text("old config")
        mounted.write_text("old config")
        row = {"Mounts":[{"Type":"bind", "Source":str(host), "Destination":"/etc/caddy/Caddyfile",
                          "RW":False, "Mode":"ro"}]}
        plan = {"caddyfile":str(host), "caddy":{"id":"pinned", "image":"pinned", "started_at":"original"}}

        def replaced_after_fingerprint(_plan):
            host.write_text("new config")
            return row

        with patch.object(backup, "input_fingerprint", side_effect=["fingerprint-before", "fingerprint-after"]), \
                patch.object(backup, "current_caddy", side_effect=replaced_after_fingerprint), \
                patch.object(backup, "container_file", return_value=mounted):
            with self.assertRaisesRegex(backup.Refusal, "contents differ"):
                backup.verified_capture_inputs(plan, [host])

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

    def test_topology_manifest_excludes_queue_contents(self):
        config = self.root/"config"
        spool = config/"spool"
        spool.mkdir(parents=True)
        (config/"main.cf").write_text("config")
        (spool/"pending-message").write_bytes(b"private message")
        archive = self.root/"topology.tar.gz"
        with tarfile.open(archive,"w:gz") as output:
            output.add(config,arcname=str(config.relative_to("/")),filter=lambda info:
                       None if info.name.startswith(str(spool.relative_to("/"))) else info)
        backup.verify_topology(archive,[config],excluded_roots=(spool,))
        with tarfile.open(archive,"r:gz") as source:
            self.assertFalse(any("spool" in item.name for item in source))

    def test_generated_topology_tar_excludes_spool_while_queue_remains_separate(self):
        storage = self.root/"data"
        config = storage/"config"
        spool = config/"spool"
        spool.mkdir(parents=True)
        (config/"main.cf").write_text("mail configuration")
        (spool/"pending").write_bytes(b"queued message bytes")
        plan = {"storage_root":str(storage),"postfix_spool":str(spool),"compose_files":[],
                "compose_env_files":[],"env_files":[]}
        topology = self.root/"urmail-topology-20261202T120000Z.tar.gz"
        queue = self.root/"urmail-postfix-queue-20261202T120000Z.tar.gz"
        with patch.dict(backup.TOPOLOGY_TARGETS,{str(config):("compose/config","dir")}):
            paths = backup.tar_inputs(plan)
            subprocess.run(backup.topology_tar_command(topology,plan,paths),check=True,capture_output=True)
        subprocess.run(["tar","--numeric-owner","-czf",str(queue),"-C",str(storage),"--","config/spool"],
                       check=True,capture_output=True)
        with tarfile.open(topology,"r:gz") as archive:
            names = {item.name for item in archive}
        with tarfile.open(queue,"r:gz") as archive:
            queue_names = {item.name for item in archive}
        self.assertTrue(any(name.endswith("config/main.cf") for name in names))
        self.assertFalse(any("config/spool" in name for name in names))
        self.assertTrue(queue.is_file())
        self.assertIn("config/spool/pending",queue_names)
        source = backup.__file__ and Path(backup.__file__).read_text()
        self.assertEqual(source.count("monitored(topology_tar_command(bundle, plan, topology_paths)"),2)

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
                for suffix in ("mail","postfix-queue","config"):
                    (stage/f"urmail-{suffix}-{stamp}.tar.gz").write_bytes(suffix.encode())
                for path in stage.iterdir():
                    if path.is_file() and "topology" not in path.name:
                        kind = "sqlite-snapshot" if path.suffix == ".sqlite" else (
                            "postfix_queue_tar" if "postfix-queue" in path.name else "tar.gz")
                        artifacts.append({"name":path.name,"size":path.stat().st_size,
                                          "sha256":backup.file_hash(path),"kind":kind})
                (stage/f"urmail-{stamp}.sha256").write_text("".join(a["sha256"]+"  "+a["name"]+"\n" for a in artifacts))
                (stage/f"urmail-{stamp}.manifest.json").write_text(json.dumps({
                    "scope":"local-mail-and-metadata","consistent_maintenance":True,"artifacts":artifacts}))
                if concurrent:
                    writer.execute("insert into sample values(1)")
                    writer.commit()
        with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"root_binary",return_value="/fixture/cmd"), \
                patch.object(backup,"assert_no_open_writers"), patch.object(backup,"env_inputs",return_value={"PATH":"/bin"}), \
                patch.object(backup,"root_paths",return_value=[db, site]), patch.object(backup,"tar_inputs",return_value=[site]), \
                patch.dict(backup.TOPOLOGY_TARGETS,{str(site):("compose/config","dir")}), \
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

    def test_project_service_env_is_pinned_and_restore_allowlisted(self):
        project = Path("/root/p4-cutover/checkout")
        expected = {
            ".env": ("compose/project/env", "file"),
            "urmail.env": ("compose/project/urmail.env", "file"),
        }
        self.assertEqual(set(backup.PROJECT_ENV_FILES), set(expected))
        for name, slot in expected.items():
            target = project/name
            self.assertEqual(backup.TOPOLOGY_TARGETS[str(target)], slot)
        override = project/"compose.override.yaml"
        self.assertEqual(backup.TOPOLOGY_TARGETS[str(override)],
                         ("compose/project/compose.override.yaml", "file"))
        override_yml = project/"compose.override.yml"
        self.assertEqual(backup.TOPOLOGY_TARGETS[str(override_yml)],
                         ("compose/project/compose.override.yml", "file"))
        observability_override = project/"compose.observability.override.yaml"
        self.assertEqual(backup.TOPOLOGY_TARGETS[str(observability_override)],
                         ("compose/project/compose.observability.override.yaml", "file"))
        paths = [project/name for name in backup.PROJECT_ENV_FILES]
        paths.extend([override, observability_override])
        expected["compose.override.yaml"] = ("compose/project/compose.override.yaml", "file")
        expected["compose.observability.override.yaml"] = (
            "compose/project/compose.observability.override.yaml", "file")
        self.assertEqual(backup.topology_targets_for_paths(paths), {
            str(project/name): slot for name, slot in expected.items()
        })
        inputs = backup.tar_inputs({
            "storage_root": "/home/user-data",
            "compose_files": [],
            "compose_env_files": [str(path) for path in paths],
            "env_files": [],
        })
        self.assertIn(project/"urmail.env", inputs)

    def test_topology_manifest_adds_only_fixed_slots_and_checksum(self):
        stamp = "20261202T120000Z"
        bundle = self.root/f"urmail-topology-{stamp}.tar.gz"
        bundle.write_bytes(b"synthetic topology")
        manifest = self.root/f"urmail-{stamp}.manifest.json"
        manifest.write_text(json.dumps({"version":3,"layout_version":1,"artifacts":[],"slots":{}}))
        checksums = self.root/f"urmail-{stamp}.sha256"
        checksums.write_text("")
        with patch.object(backup,"secure",side_effect=trusted), patch.dict(backup.TOPOLOGY_TARGETS, {
                "/tmp/site/config": ("compose/config", "dir"),
                "/tmp/site/compose.yml": ("compose/project/compose.yml", "file")}):
            backup.attach_topology_artifact(manifest,bundle,stamp,[Path("/tmp/site/config"),Path("/tmp/site/compose.yml")])
        data = json.loads(manifest.read_text())
        self.assertEqual(data["slots"]["compose/config"], {
            "artifact":bundle.name,"archive_path":"tmp/site/config","target_path":"/tmp/site/config","kind":"dir"})
        self.assertEqual(data["slots"]["compose/project/compose.yml"]["target_path"],"/tmp/site/compose.yml")
        self.assertEqual(checksums.read_text(),f"{backup.file_hash(bundle)}  {bundle.name}\n")
        with patch.dict(backup.TOPOLOGY_TARGETS, {"/tmp/site/compose.yml": ("compose/project/compose.yml", "file")}):
            with self.assertRaisesRegex(backup.Refusal,"fixed Compose topology targets"):
                backup.topology_targets_for_paths([Path("/tmp/site/evil")])

    def test_restore_stage_uses_fixed_target_and_openat_extraction(self):
        old_root = backup.RESTORE_STAGE_ROOT
        stage_root = self.root/"restore-stage"
        backup.RESTORE_STAGE_ROOT = stage_root
        self.addCleanup(setattr,backup,"RESTORE_STAGE_ROOT",old_root)
        files = {
            "/root/p4-cutover/checkout/compose.yaml":
                ("compose/project/compose.yaml", b"services: {}\n"),
            "/root/p4-cutover/checkout/compose.override.yaml":
                ("compose/project/compose.override.yaml", b"services: {}\n"),
            "/root/p4-cutover/checkout/compose.observability.override.yaml":
                ("compose/project/compose.observability.override.yaml", b"services: {}\n"),
            "/root/p4-cutover/checkout/.env":
                ("compose/project/env", b"URMAIL_IMAGE_VERSION=fixture\n"),
            "/root/p4-cutover/checkout/urmail.env":
                ("compose/project/urmail.env", b"URMAIL_CONFIG_DIR=/fixture\n"),
        }
        tar_path = self.root/"urmail-topology-20261202T120000Z.tar.gz"
        with tarfile.open(tar_path,"w:gz") as output:
            for target, (_, body) in files.items():
                info = tarfile.TarInfo(target.lstrip("/"))
                info.size = len(body)
                info.mode = 0o600
                output.addfile(info,io.BytesIO(body))
        artifact = {"name":"urmail-topology-20261202T120000Z.tar.gz","kind":"compose_topology_tar",
                    "size":tar_path.stat().st_size,"sha256":backup.file_hash(tar_path)}
        manifest_path = self.root/"manifest.json"
        targets = {target:(slot,"file") for target,(slot,_) in files.items()}
        manifest_path.write_text(json.dumps({"version":3,"layout_version":1,"artifacts":[artifact],"slots":{
            slot:{"artifact":artifact["name"],"archive_path":target.lstrip("/"),
                  "target_path":target,"kind":"file"}
            for target,(slot,_) in files.items()}}))
        def open_test_root(path,create):
            path.mkdir(mode=0o700,parents=True,exist_ok=True)
            return os.open(path,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
        with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"open_fixed_directory",side_effect=open_test_root), \
                patch.object(backup,"verify_private_root_fd",return_value=None), \
                patch.dict(backup.TOPOLOGY_TARGETS,targets):
            stage = stage_root/"20261202T120000Z"
            backup.restore_stage(manifest_path,tar_path,stage)
            for target,(slot,body) in files.items():
                self.assertEqual((stage/slot.replace("/","_")).read_bytes(),body)
            self.assertEqual(stage.stat().st_mode & 0o777,0o700)
            malicious = json.loads(manifest_path.read_text())
            malicious["slots"]["compose/project/env"]["target_path"] = "/etc/cron.d/pwn"
            manifest_path.write_text(json.dumps(malicious))
            with self.assertRaisesRegex(backup.Refusal,"fixed allowlist"):
                backup.restore_stage(manifest_path,tar_path,stage_root/"20261202T120001Z")

    def test_restore_stage_rejects_traversal_and_links(self):
        old_root = backup.RESTORE_STAGE_ROOT
        backup.RESTORE_STAGE_ROOT = self.root/"safe-stage"
        self.addCleanup(setattr,backup,"RESTORE_STAGE_ROOT",old_root)
        target = "/root/p4-cutover/checkout/compose.yml"
        slot_name = "compose/project/compose.yml"
        artifact_name = "urmail-topology-20261202T120000Z.tar.gz"
        manifest_path = self.root/"manifest.json"
        for index, member in enumerate(("root/p4-cutover/checkout/../evil.yml", "root/p4-cutover/checkout/link"),1):
            archive_path = self.root/artifact_name
            with tarfile.open(archive_path,"w:gz") as output:
                info = tarfile.TarInfo(member)
                if member.endswith("link"):
                    info.type = tarfile.SYMTYPE
                    info.linkname = "/etc/passwd"
                else:
                    body = b"bad"
                    info.size = len(body)
                    output.addfile(info,io.BytesIO(body))
                    continue
                output.addfile(info)
            art = {"name":artifact_name,"kind":"compose_topology_tar","size":archive_path.stat().st_size,
                   "sha256":backup.file_hash(archive_path)}
            manifest_path.write_text(json.dumps({"version":3,"layout_version":1,"artifacts":[art],"slots":{
                slot_name:{"artifact":artifact_name,"archive_path":target.lstrip("/"),"target_path":target,"kind":"file"}}}))
            def open_test_root(path,create):
                path.mkdir(mode=0o700,parents=True,exist_ok=True)
                return os.open(path,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
            with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"open_fixed_directory",side_effect=open_test_root), \
                    patch.object(backup,"verify_private_root_fd",return_value=None), \
                    patch.dict(backup.TOPOLOGY_TARGETS,{target:(slot_name,"file")}):
                with self.assertRaises(backup.Refusal):
                    backup.restore_stage(manifest_path,archive_path,backup.RESTORE_STAGE_ROOT/f"20261202T1200{index:02d}Z")

    def test_restore_stage_rejects_directory_traversal_without_creating_sentinel(self):
        old_root = backup.RESTORE_STAGE_ROOT
        backup.RESTORE_STAGE_ROOT = self.root/"private-stage"
        self.addCleanup(setattr,backup,"RESTORE_STAGE_ROOT",old_root)
        target = "/home/user-data/config"
        slot_name = "compose/config"
        artifact_name = "urmail-topology-20261202T120000Z.tar.gz"
        archive_path = self.root/artifact_name
        member_name = "home/user-data/config/../stage_escape_sentinel/"
        with tarfile.open(archive_path,"w:gz") as output:
            info = tarfile.TarInfo(member_name)
            info.type = tarfile.DIRTYPE
            output.addfile(info)
        art = {"name":artifact_name,"kind":"compose_topology_tar","size":archive_path.stat().st_size,
               "sha256":backup.file_hash(archive_path)}
        manifest_path = self.root/"manifest.json"
        manifest_path.write_text(json.dumps({"version":3,"layout_version":1,"artifacts":[art],"slots":{
            slot_name:{"artifact":artifact_name,"archive_path":target.lstrip("/"),"target_path":target,"kind":"dir"}}}))
        stage_root = backup.RESTORE_STAGE_ROOT
        def open_test_root(path,create):
            path.mkdir(mode=0o700,parents=True,exist_ok=True)
            return os.open(path,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
        with patch.object(backup,"secure",side_effect=trusted), patch.object(backup,"open_fixed_directory",side_effect=open_test_root), \
                patch.object(backup,"verify_private_root_fd",return_value=None), \
                patch.dict(backup.TOPOLOGY_TARGETS,{target:(slot_name,"dir")}):
            with self.assertRaisesRegex(backup.Refusal,"empty, dot or parent"):
                backup.restore_stage(manifest_path,archive_path,stage_root/"20261202T120001Z")
        self.assertFalse((stage_root/"stage_escape_sentinel").exists())

    def test_fixed_restore_directory_rejects_untrusted_intermediate_owner_or_mode(self):
        safe = SimpleNamespace(st_mode=backup.stat.S_IFDIR|0o755,st_uid=0)
        with patch.object(backup.os,"fstat",return_value=safe):
            fd = backup.open_fixed_directory(self.root,create=False)
            os.close(fd)

        for untrusted in (SimpleNamespace(st_mode=backup.stat.S_IFDIR|0o755,st_uid=1000),
                          SimpleNamespace(st_mode=backup.stat.S_IFDIR|0o777,st_uid=0)):
            with self.subTest(untrusted=untrusted):
                with patch.object(backup.os,"open",side_effect=[10,11,12]), \
                        patch.object(backup.os,"close"), \
                        patch.object(backup.os,"fstat",side_effect=[safe,untrusted]):
                    with self.assertRaisesRegex(backup.Refusal,"root-owned and not group/world writable"):
                        backup.open_fixed_directory(Path("/stage/root"),create=False)

    def test_compose_worker_units_and_package_timer_migration_are_wired_fail_closed(self):
        service = Path(__file__).parents[1]/"packaging/systemd/urmail-compose-backup.service"
        timer = Path(__file__).parents[1]/"packaging/systemd/urmail-compose-backup.timer"
        build = Path(__file__).parents[1]/"packaging/deb/build.sh"
        service_text, timer_text, build_text = service.read_text(), timer.read_text(), build.read_text()
        self.assertIn("ExecStartPre=/usr/bin/python3 /usr/libexec/urmail/compose-mail-backup.py pin",service_text)
        self.assertIn("ExecStopPost=/usr/bin/python3 /usr/libexec/urmail/compose-mail-backup.py resume",service_text)
        self.assertIn("OnCalendar=daily",timer_text)
        self.assertIn("systemctl disable --now urmail-backup-auto.timer",build_text)
        self.assertIn("&& systemctl enable --now urmail-compose-backup.timer",build_text)
        self.assertIn("systemctl disable --now urmail-compose-backup.timer",build_text)
        migration = build_text[build_text.index("if systemctl disable --now urmail-backup-auto.timer"):]
        migration = migration[:migration.index("\n  fi\nfi")]
        old_disable = migration.index("systemctl disable --now urmail-backup-auto.timer")
        old_stop = migration.index("systemctl stop urmail-backup-auto.service")
        preflight = migration.index("compose-mail-backup.py check --plan /etc/urmail/compose-backup-plan.json")
        new_enable = migration.index("systemctl enable --now urmail-compose-backup.timer")
        failure_cleanup = migration[migration.index("else") :]
        self.assertLess(old_disable,old_stop)
        self.assertLess(old_stop,preflight)
        self.assertLess(preflight,new_enable)
        self.assertIn("Compose backup preflight or schedule migration failed",failure_cleanup)
        self.assertRegex(failure_cleanup,r"compose_backup_disable_schedules \|\| exit 1\n\s+exit 1")
        self.assertIn("compose_backup_disable_schedules || exit 1",failure_cleanup)
        cleanup = build_text[build_text.index("compose_backup_disable_schedules() {"):]
        self.assertIn("systemctl disable --now urmail-compose-backup.timer",cleanup)
        self.assertIn("systemctl disable --now urmail-backup-auto.timer",cleanup)
        self.assertIn("timer_is_disabled urmail-compose-backup.timer",cleanup)
        self.assertIn("timer_is_disabled urmail-backup-auto.timer",cleanup)
        self.assertIn("# A live Compose inventory is required",build_text)

    def test_compose_postinst_atomically_selects_package_cli_without_touching_versioned_binaries(self):
        build_text = (Path(__file__).parents[1]/"packaging/deb/build.sh").read_text()
        postinst = build_text.split('cat >"$STAGE/DEBIAN/postinst" <<\'EOF\'\n',1)[1].split("\nEOF",1)[0]
        self.assertIn('CLI_LINK=/usr/local/bin/urmailctl-current',postinst)
        self.assertIn('CLI_TMP="/usr/local/bin/.urmailctl-current.$$"',postinst)
        self.assertIn('[ -L "$CLI_LINK" ]',postinst)
        create = postinst.index("ln -s /usr/bin/urmailctl")
        replace = postinst.index('mv -Tf "$CLI_TMP" "$CLI_LINK"')
        verify = postinst.index('[ "$(readlink "$CLI_LINK")" = /usr/bin/urmailctl ]')
        pin = postinst.index("compose-mail-backup.py pin")
        self.assertLess(create,replace)
        self.assertLess(replace,verify)
        self.assertLess(verify,pin)
        self.assertNotIn("rm -f /usr/local/bin/urmailctl-",postinst)
        self.assertIn("systemctl disable --now urmail-backup-auto.timer",postinst)
        self.assertIn("systemctl disable --now urmail-compose-backup.timer",postinst)

    def test_compose_postinst_all_cli_pin_and_timer_failures_fail_closed(self):
        build_text = (Path(__file__).parents[1]/"packaging/deb/build.sh").read_text()
        postinst = build_text.split('cat >"$STAGE/DEBIAN/postinst" <<\'EOF\'\n',1)[1].split("\nEOF",1)[0]
        self.assertIn('if [ -x /usr/bin/urmailctl ] \\',postinst)
        self.assertIn('&& { [ ! -e "$CLI_LINK" ] && [ ! -L "$CLI_LINK" ] || [ -L "$CLI_LINK" ]; }; then',postinst)
        self.assertIn('&& mv -Tf "$CLI_TMP" "$CLI_LINK" \\',postinst)
        self.assertIn('rm -f "$CLI_TMP" || CLI_READY=0',postinst)
        self.assertIn('if [ "$CLI_READY" -eq 1 ] \\',postinst)
        self.assertIn('compose-mail-backup.py check --plan /etc/urmail/compose-backup-plan.json',postinst)
        self.assertIn('compose-mail-backup.py check --plan /etc/urmail/compose-backup-plan.json >/dev/null \\',postinst)
        cli_pin_failure = postinst[postinst.index('if [ "$CLI_READY" -eq 1'):]
        self.assertIn('else\n    echo "ERROR: Compose CLI selection or pinned-plan validation failed',cli_pin_failure)
        self.assertIn("compose_backup_disable_schedules || exit 1",cli_pin_failure)
        self.assertIn("compose_backup_disable_schedules || exit 1\n    exit 1\n  fi",cli_pin_failure)
        self.assertIn("timer_is_disabled urmail-backup-auto.timer",postinst)
        self.assertIn("timer_is_disabled urmail-compose-backup.timer",postinst)
        self.assertIn("service_is_stopped urmail-backup-auto.service",postinst)
        self.assertIn("service_is_stopped urmail-compose-backup.service",postinst)
        self.assertIn('systemctl show --property=ActiveState --value "$1"',postinst)
        self.assertIn('systemctl show --property=UnitFileState --value "$1"',postinst)
        self.assertIn('systemctl show --property=Job --value "$1"',postinst)
        self.assertIn('job=$(systemctl show --property=Job --value "$1") || return 1',postinst)
        self.assertIn('[ -z "$job" ] || [ "$job" = 0 ]',postinst)
        self.assertIn('echo "ERROR: could not confirm both automatic backup schedules and services are stopped" >&2',postinst)

    def test_compose_postinst_marker_without_docker_socket_fails_closed(self):
        build_text = (Path(__file__).parents[1]/"packaging/deb/build.sh").read_text()
        postinst = build_text.split('cat >"$STAGE/DEBIAN/postinst" <<\'EOF\'\n',1)[1].split("\nEOF",1)[0]
        marker_branch = postinst[postinst.index("if [ -f /root/p4-cutover/checkout/.env ]; then"):]
        marker_branch = marker_branch[:marker_branch.index("\n  CLI_LINK=")]
        self.assertIn("if [ ! -S /var/run/docker.sock ]; then",marker_branch)
        self.assertIn("compose_backup_disable_schedules || exit 1",marker_branch)
        self.assertIn("exit 1",marker_branch)


if __name__ == "__main__":
    unittest.main()
