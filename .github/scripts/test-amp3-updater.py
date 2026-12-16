#!/usr/bin/env python3
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import call, patch
import zipfile

SOURCE = Path(__file__).resolve().parents[2] / "deploy/amp3/updater.py"
spec = importlib.util.spec_from_file_location("updater", SOURCE)
u = importlib.util.module_from_spec(spec)
spec.loader.exec_module(u)


def make_blob(run=74, channel="development", compatibility="a" * 64, **kwargs):
    data = {"dune-admin": b"\x7fELFfixture",
            "amp3/monitor.sh": b"#!/bin/sh\nexit 0\n",
            "amp3/namespace.sh": b"#!/bin/sh\nexit 0\n",
            "build.json": json.dumps({"protocol": 1, "run": run, "channel": channel, "data_compatibility": compatibility}).encode()}
    data.update(kwargs)
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w") as z:
        for name, value in data.items():
            z.writestr(name, value)
    return out.getvalue()


def row(channel, run, **extra):
    return {"tag_name": f"amp3-{channel}-{run}", "prerelease": channel == "development",
            "draft": False, "assets": [{"name": u.ASSET}, {"name": "checksums.txt"}], **extra}


class UpdaterTests(unittest.TestCase):
    def test_channel_selection_numeric_and_draft_filter(self):
        rows = [row("development", 9), row("development", 100, draft=True),
                row("development", 74), row("stable", 99), row("development", 75, assets=[])]
        with patch.object(u, "read_url", return_value=json.dumps(rows).encode()) as fetch:
            self.assertEqual(u.release("development"), (74, "amp3-development-74"))
            self.assertIn("?per_page=100", fetch.call_args.args[0])
        with patch.object(u, "read_url", return_value=json.dumps(row("stable", 75)).encode()) as fetch:
            self.assertEqual(u.release("stable"), (75, "amp3-stable-75"))
            self.assertTrue(fetch.call_args.args[0].endswith("/latest"))

    def test_stable_rejects_unrelated_release(self):
        with patch.object(u, "read_url", return_value=b'{"tag_name":"v0.99.0"}'):
            self.assertIsNone(u.release("stable"))

    def test_bundle_validation(self):
        blob = make_blob(**{"../../unexpected": b"ignored"})
        with tempfile.TemporaryDirectory() as tmp:
            dest = Path(tmp) / "stage"
            dest.mkdir()
            u.unpack(blob, hashlib.sha256(blob).hexdigest(), dest, "amp3-development-74")
            self.assertTrue((dest / "dune-admin").exists())
            self.assertFalse((Path(tmp) / "unexpected").exists())
        for data, digest, tag in (
            (blob, "0" * 64, "amp3-development-74"),
            (blob, hashlib.sha256(blob).hexdigest(), "amp3-stable-74"),
            (blob, hashlib.sha256(blob).hexdigest(), "amp3-development-75"),
            (make_blob(**{"dune-admin": b"not ELF"}), None, "amp3-development-74"),
        ):
            with tempfile.TemporaryDirectory() as tmp:
                with self.assertRaises((RuntimeError, ValueError)):
                    u.unpack(data, digest or hashlib.sha256(data).hexdigest(), Path(tmp), tag)

    def test_downgrade_blocked(self):
        with patch.object(u, "local_info", return_value={"channel": "stable", "current": "amp3-74"}), \
             patch.object(u, "current", return_value={"run": 74, "channel": "stable"}), \
             patch.object(u, "release", return_value=(70, "amp3-stable-70")):
            self.assertFalse(u.info()["needs_update"])
            self.assertIn("downgrade blocked", u.info()["message"])

    def test_explicit_cross_channel_downgrade(self):
        installed = {"run": 90, "channel": "development"}
        target = (85, "amp3-stable-85")
        self.assertTrue(u.eligible(installed, target, "stable"))
        self.assertFalse(u.eligible(installed, (80, "amp3-development-80"), "development"))
        self.assertFalse(u.eligible({"run": 90, "channel": "stable"}, (80, "amp3-development-80"), "development"))
        confirm = {"target": target[1], "current": "amp3-90", "allow_downgrade": True}
        self.assertTrue(u.validate_request(installed, target, "stable", confirm)["allow_downgrade"])
        for bad in (None, {**confirm, "target": "amp3-stable-86"},
                    {**confirm, "current": "amp3-89"}, {**confirm, "allow_downgrade": False}):
            with self.assertRaises(RuntimeError):
                u.validate_request(installed, target, "stable", bad)
        self.assertFalse(u.compatible({}, {}))
        self.assertFalse(u.compatible({"data_compatibility": "a" * 64}, {"data_compatibility": "b" * 64}))
        self.assertTrue(u.compatible({"data_compatibility": "a" * 64}, {"data_compatibility": "a" * 64}))

    def test_downgrade_backup_compatibility_and_reuse(self):
        for mode in ("success", "incompatible", "backup_failure", "health_failure"):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp) / "root"
                old = root / "versions" / "amp3-development-90"
                old.mkdir(parents=True)
                (old / "amp3").mkdir()
                (old / "amp3/namespace.sh").write_bytes(b"#!/bin/sh\nexit 0\n")
                installed = {"protocol":1,"run":90,"channel":"development","data_compatibility":"a"*64}
                (old / "build.json").write_text(json.dumps(installed))
                (root / "current").symlink_to(old)
                state = Path(tmp) / "state"
                state.mkdir()
                (state / "channel").write_text("stable")
                (state / "request.json").write_text(json.dumps({"tag":"amp3-stable-85","from_run":90,"from_channel":"development","allow_downgrade":True}))
                blob = make_blob(85, "stable", "b"*64 if mode == "incompatible" else "a"*64)
                sums = (hashlib.sha256(blob).hexdigest() + "  " + u.ASSET).encode()
                def fetch(url, limit):
                    if url.endswith("checksums.txt"):
                        return sums
                    if url.endswith(u.ASSET):
                        return blob
                    return json.dumps(row("stable", 85)).encode()
                with patch.object(u, "ROOT", root), patch.object(u, "STATE", state), \
                     patch.object(u, "trusted_dir"), patch.object(u, "read_url", side_effect=fetch), \
                     patch.object(u, "systemctl", return_value=0) as ctl, \
                     patch.object(u, "healthy", return_value=mode != "health_failure"), \
                     patch.object(u, "backup_dashboard", side_effect=RuntimeError("backup failed") if mode == "backup_failure" else None) as backup:
                    if mode == "success":
                        u.install()
                        backup.assert_called_once_with("amp3-stable-85")
                        self.assertEqual((root / "current").resolve().name, "amp3-stable-85")
                        # CI runs as an ordinary user, not the root updater.
                        # Simulate root ownership ONLY for the staged fixture
                        # files; retain real file modes and contents so reuse
                        # still exercises the production integrity checks.
                        staged = root / "versions" / "amp3-stable-85"
                        real_lstat = Path.lstat
                        def fixture_lstat(path, *args, **kwargs):
                            st = real_lstat(path, *args, **kwargs)
                            if path in {staged / name for name in u.FILES}:
                                from types import SimpleNamespace
                                return SimpleNamespace(st_mode=st.st_mode, st_uid=0)
                            return st
                        u.switch(old)
                        with patch.object(Path, "lstat", fixture_lstat):
                            u.install()
                            self.assertEqual((root / "current").resolve(), staged)
                            self.assertEqual(backup.call_count, 2)
                            # A modified staged executable must never be reused.
                            u.switch(old)
                            (staged / "dune-admin").write_bytes(b"tampered")
                            with self.assertRaisesRegex(RuntimeError, "differs from published bundle"):
                                u.install()
                            self.assertEqual((root / "current").resolve(), old)
                            self.assertEqual(backup.call_count, 2)
                    else:
                        with self.assertRaises(RuntimeError):
                            u.install()
                        self.assertEqual((root / "current").resolve(), old)
                        if mode == "incompatible":
                            ctl.assert_not_called()
                            backup.assert_not_called()

    def test_update_rollback_and_success(self):
        for health in (False, True):
            with self.subTest(health=health), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp) / "root"
                versions = root / "versions"
                old = versions / "amp3-development-73"
                old.mkdir(parents=True)
                (old / "amp3").mkdir()
                (old / "amp3/namespace.sh").write_bytes(b"#!/bin/sh\nexit 0\n")
                (old / "build.json").write_text('{"protocol":1,"run":73,"channel":"development"}')
                (root / "current").symlink_to(old)
                state = Path(tmp) / "state"
                state.mkdir()
                (state / "channel").write_text("development")
                (state / "request.json").write_text(json.dumps({"tag":"amp3-development-74","from_run":73,"from_channel":"development","allow_downgrade":False}))
                blob = make_blob()
                sums = (hashlib.sha256(blob).hexdigest() + "  " + u.ASSET).encode()
                def fetch(url, limit):
                    if url.endswith("checksums.txt"):
                        return sums
                    if url.endswith(u.ASSET):
                        return blob
                    return json.dumps(row("development", 74)).encode()
                with patch.object(u, "ROOT", root), patch.object(u, "STATE", state), \
                     patch.object(u, "trusted_dir"), patch.object(u, "read_url", side_effect=fetch), \
                     patch.object(u, "systemctl", return_value=0) as ctl, patch.object(u, "healthy", return_value=health):
                    if health:
                        u.install()
                        self.assertEqual((root / "current").resolve().name, "amp3-development-74")
                    else:
                        with self.assertRaises(RuntimeError):
                            u.install()
                        self.assertEqual((root / "current").resolve(), old)
                    self.assertTrue(old.exists())
                    ctl.assert_has_calls([
                        call("stop", "dune-admin-amp3-recover.timer"),
                        call("stop", "dune-admin-amp3-recover.service"),
                        call("stop", "dune-admin-proxy.service", "dune-admin.service"),
                    ])
                    self.assertEqual(ctl.call_args_list[-1],
                                     call("start", "dune-admin-amp3-recover.timer", check=False))
                    for invocation in ctl.call_args_list:
                        self.assertNotIn("amp3.service", invocation.args)
                        self.assertNotIn("amp3-bus.service", invocation.args)

    def test_recovery_stop_failure_aborts_before_switch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "root"
            old = root / "versions" / "amp3-development-73"
            old.mkdir(parents=True)
            (old / "amp3").mkdir()
            (old / "amp3/namespace.sh").write_bytes(b"#!/bin/sh\nexit 0\n")
            (old / "build.json").write_text('{"protocol":1,"run":73,"channel":"development"}')
            (root / "current").symlink_to(old)
            state = Path(tmp) / "state"
            state.mkdir()
            (state / "channel").write_text("development")
            (state / "request.json").write_text(json.dumps({"tag":"amp3-development-74","from_run":73,"from_channel":"development","allow_downgrade":False}))
            blob = make_blob()
            sums = (hashlib.sha256(blob).hexdigest() + "  " + u.ASSET).encode()
            def fetch(url, limit):
                if url.endswith("checksums.txt"):
                    return sums
                if url.endswith(u.ASSET):
                    return blob
                return json.dumps(row("development", 74)).encode()
            def control(*args, **kwargs):
                if args == ("stop", "dune-admin-amp3-recover.service"):
                    raise RuntimeError("recovery stop failed")
                return 0
            with patch.object(u, "ROOT", root), patch.object(u, "STATE", state), \
                 patch.object(u, "trusted_dir"), patch.object(u, "read_url", side_effect=fetch), \
                 patch.object(u, "systemctl", side_effect=control) as ctl, \
                 patch.object(u, "healthy") as health:
                with self.assertRaisesRegex(RuntimeError, "recovery stop failed"):
                    u.install()
                self.assertEqual((root / "current").resolve(), old)
                self.assertNotIn(call("stop", "dune-admin-proxy.service", "dune-admin.service"), ctl.call_args_list)
                self.assertEqual(ctl.call_args_list[-1],
                                 call("start", "dune-admin-amp3-recover.timer", check=False))
                health.assert_not_called()


if __name__ == "__main__":
    unittest.main()
