"""Exercise the deployment scripts without root, Podman or a live game."""
import base64
import json
import os
import re
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2] / "deploy" / "amp3"


class RecoveryTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.log = self.root / "actions"
        self.config = self.root / "etc"
        self.config.mkdir()
        (self.config / "amp3-shard").write_text("amp3-shard-auto\n")
        for pid, ns in [(100, "new"), (200, "new"), (201, "old")]:
            dest = self.root / "proc" / str(pid) / "ns"
            dest.mkdir(parents=True)
            target = self.root / ns
            target.touch()
            (dest / "net").symlink_to(target)
        self.env = dict(os.environ, LOG=str(self.log), SHARD_PID="100",
                        MAIN_PID="200", DASH_ACTIVE="yes",
                        PROXY_ENABLED="yes", PROXY_ACTIVE="yes")
        self.stub("id", 'echo 0')
        self.stub("runuser", 'test -n "$SHARD_PID" && printf "%s\\n" "$SHARD_PID"')
        self.stub("systemctl", r'''
case "$1:$3" in
    is-active:dune-admin.service) test "$DASH_ACTIVE" = yes ;;
    is-active:dune-admin-proxy.service) test "$PROXY_ACTIVE" = yes ;;
    is-enabled:dune-admin-proxy.service) test "$PROXY_ENABLED" = yes ;;
    show:*) printf '%s\n' "$MAIN_PID" ;;
    restart:*|start:*) printf '%s\n' "$*" >> "$LOG" ;;
    *) exit 99 ;;
esac
''')
        self.script = self.copy_script("namespace.sh", {
            "PATH=/usr/sbin:/usr/bin:/sbin:/bin": f"PATH={self.bin}:/usr/bin:/bin",
            "/etc/dune-admin/": str(self.config) + "/",
            "/proc/": str(self.root / "proc") + "/",
        })

    def stub(self, name, body):
        p = self.bin / name
        p.write_text("#!/bin/sh\n" + body + "\n")
        p.chmod(0o755)

    def copy_script(self, name, replacements):
        text = (ROOT / name).read_text()
        for old, new in replacements.items():
            text = text.replace(old, new)
        p = self.root / name
        p.write_text(text)
        return p

    def recover(self, **changes):
        self.env.update(changes)
        result = subprocess.run(["sh", self.script, "recover"], env=self.env,
                                capture_output=True, text=True, timeout=15)
        self.assertEqual(result.returncode, 0, result.stderr)
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_healthy(self):
        self.assertEqual(self.recover(), [])

    def test_missing_shard(self):
        self.assertEqual(self.recover(SHARD_PID=""), [])

    def test_manual_dashboard_stop(self):
        self.assertEqual(self.recover(DASH_ACTIVE="no", MAIN_PID="201"), [])

    def test_recreated_shard(self):
        self.assertEqual(self.recover(MAIN_PID="201"),
                         ["restart dune-admin.service dune-admin-proxy.service"])

    def test_recreated_shard_disabled_proxy(self):
        self.assertEqual(self.recover(MAIN_PID="201", PROXY_ENABLED="no", PROXY_ACTIVE="no"),
                         ["restart dune-admin.service"])

    def test_failed_boot_dependency(self):
        self.assertEqual(self.recover(PROXY_ACTIVE="no"),
                         ["start dune-admin-proxy.service"])

    def test_disabled_proxy_not_started(self):
        self.assertEqual(self.recover(PROXY_ENABLED="no", PROXY_ACTIVE="no"), [])

    def test_invalid_pid(self):
        self.assertEqual(self.recover(SHARD_PID="bad"), [])

    def test_pin_selects_persistent_world(self):
        self.stub("id", "echo 999")
        self.stub("podman", r'''
case "$1" in
    ps) printf '%s\n' amp3-shard-other amp3-shard-recreated ;;
    inspect)
        case "$3:$4" in
            *Mounts*:amp3-shard-other) echo /other/duneawakening ;;
            *Mounts*:amp3-shard-recreated) echo /world/duneawakening ;;
            *State.Pid*:amp3-shard-other) echo 101 ;;
            *State.Pid*:amp3-shard-recreated) echo 100 ;;
            *) exit 1 ;;
        esac ;;
    exec) exit 0 ;;
    *) exit 1 ;;
esac
''')
        script = self.copy_script("monitor.sh", {
            "PATH=/usr/bin:/bin": f"PATH={self.bin}:/usr/bin:/bin",
            "/etc/dune-admin/": str(self.config) + "/",
            "/usr/bin/podman": str(self.bin / "podman"),
        })
        pin = self.config / "amp3-datastore"
        def query():
            return subprocess.run(["sh", script, "amp3-shard-auto", "pid"],
                                  capture_output=True, text=True, timeout=10)
        pin.write_text("/world/duneawakening\n")
        result = query()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.strip(), "100")
        pin.write_text("/missing/duneawakening\n")
        self.assertNotEqual(query().returncode, 0)
        pin.unlink()
        self.assertNotEqual(query().returncode, 0)

    def mock_epmd(self, mq, game="4369", admin="4569"):
        epmd = mq / "opt/erlang/lib/erlang/erts-fixture/bin/epmd"
        epmd.write_text(f"""#!/bin/sh
test "$*" = "-port $ERL_EPMD_PORT -names" || exit 2
if read -r unexpected; then exit 3; fi
echo "name rabbitmqcli-443-rabbit at port 50000"
echo "name rabbit-game-other at port 25670"
case "$2" in {game}) echo "name rabbit-game at port 25672" ;; esac
case "$2" in {admin}) echo "name rabbit-admin at port 25673" ;; esac
exit 0
""")
        epmd.chmod(0o755)

    def test_broker_diagnostics_are_fixed_and_scoped(self):
        self.stub("id", "echo 999")
        self.stub("podman", 'test "$1" = exec || exit 1; shift 2; exec "$@"')
        (self.config / "amp3-shard").write_text("amp3-shard-test\n")
        world = self.root / "world"
        mq = world / "extracted" / "mq"
        (mq / "opt/erlang/lib/erlang/erts-fixture/bin").mkdir(parents=True)
        self.mock_epmd(mq)
        cli = mq / "opt/rabbitmq/sbin"
        cli.mkdir(parents=True)
        for broker in ("game", "admin"):
            (world / "runtime" / f"mq-{broker}-home").mkdir(parents=True)
        for name in ("rabbitmqctl", "rabbitmq-diagnostics"):
            p = cli / name
            p.write_text('#!/bin/sh\nprintf "%s|%s|%s\\n" "$HOME" "$ERL_EPMD_PORT" "$*"\n')
            p.chmod(0o755)
        script = self.copy_script("monitor.sh", {
            "PATH=/usr/bin:/bin": f"PATH={self.bin}:/usr/bin:/bin",
            "/etc/dune-admin/": str(self.config) + "/",
            "/usr/bin/podman": str(self.bin / "podman"),
            "/amp/duneawakening": str(world),
        })
        def query(*args):
            return subprocess.run(["sh", script, "amp3-shard-test", *args],
                                  capture_output=True, text=True, timeout=10)
        for broker in ("game", "admin"):
            for action, command in (("broker-ping", "ping"),
                                    ("broker-exchanges", "list_exchanges name type")):
                result = query(action, broker)
                self.assertEqual(result.returncode, 0, result.stderr)
                home = world / "runtime" / f"mq-{broker}-home"
                port = 4369 if broker == "game" else 4569
                self.assertEqual(result.stdout.strip(),
                                 f"{home}|{port}|-n rabbit-{broker}@localhost -t 10 {command}")
        for args in (("broker-ping", "other"), ("broker-ping", "game", "eval"),
                     ("broker-exchanges", "../admin"), ("eval", "game")):
            self.assertNotEqual(query(*args).returncode, 0)

    def test_teleport_is_opt_in_and_payload_is_fixed(self):
        self.stub("id", "echo 999")
        self.stub("stat", "echo 0:640")
        self.stub("podman", 'test "$1" = exec || exit 1; shift; if [ "$1" = -i ]; then shift; fi; shift; exec "$@"')
        (self.config / "amp3-shard").write_text("amp3-shard-test\n")
        world = self.root / "world"
        mq = world / "extracted" / "mq"
        (mq / "opt/erlang/lib/erlang/erts-fixture/bin").mkdir(parents=True)
        self.mock_epmd(mq)
        cli = mq / "opt/rabbitmq/sbin"
        cli.mkdir(parents=True)
        (world / "runtime/mq-game-home").mkdir(parents=True)
        captured = self.root / "captured"
        ctl = cli / "rabbitmqctl"
        ctl.write_text('#!/bin/sh\ntest "$ERL_EPMD_PORT" = 4369 || exit 2\nprintf "%s\\n" "$@" > "' + str(captured) + '"\n')
        ctl.chmod(0o755)
        script = self.copy_script("monitor.sh", {
            "PATH=/usr/bin:/bin": f"PATH={self.bin}:/usr/bin:/bin",
            "/etc/dune-admin/": str(self.config) + "/",
            "/usr/bin/podman": str(self.bin / "podman"),
            "/amp/duneawakening": str(world),
        })
        player = "fls:example-123+/="
        token = self.config / "amp3-command-token"
        def query(*args):
            return subprocess.run(["sh", script, "amp3-shard-test", *args],
                                  capture_output=True, text=True, timeout=10)
        valid = ("broker-teleport", "game", "TeleportTo", player, "1.25", "-2", "3")
        self.assertNotEqual(query(*valid).returncode, 0)
        self.assertFalse(captured.exists())
        token.write_text("fixture_token\n")
        for args in (("broker-teleport", "admin", *valid[2:]),
                     ("broker-teleport", "game", "KickPlayer", *valid[3:]),
                     (*valid[:3], "bad;eval", *valid[4:]),
                     (*valid[:3], "a" * 129, *valid[4:]),
                     (*valid[:4], "1;eval", *valid[5:]),
                     (*valid[:4], "1000000001", *valid[5:]),
                     (*valid, "extra")):
            self.assertNotEqual(query(*args).returncode, 0)
            self.assertFalse(captured.exists())
        result = query(*valid)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.strip(), "Teleport command submitted")
        argv = captured.read_text().splitlines()
        self.assertEqual(argv[:5], ["-n", "rabbit-game@localhost", "-t", "10", "eval"])
        match = re.search(r'base64:decode\(<<"([A-Za-z0-9+/=]+)">>\)', argv[5])
        self.assertIsNotNone(match)
        envelope = json.loads(base64.b64decode(match.group(1)))
        self.assertEqual(envelope["AuthToken"], "fixture_token")
        self.assertEqual(envelope["Version"], 2)
        self.assertEqual(json.loads(envelope["MessageContent"]),
                         {"ServerCommand": "TeleportTo", "PlayerId": player,
                          "X": 1.25, "Y": -2, "Z": 3})
        self.assertNotIn("fixture_token", result.stdout + result.stderr)

        # Same broker fixture, with strict typed game command payloads.
        def command(payload):
            return query("broker-command", "game", base64.b64encode(json.dumps(payload).encode()).decode())

        captured.unlink()
        generic = {"ServerCommand": "ServiceBroadcast", "BroadcastType": "Generic",
                   "BroadcastPayload": {"BroadcastDuration": 30, "LocalizedText": [
                       {"Key": "en", "Title": 'Title "quoted"', "Body": "Hello — Arrakis!"}]}}
        for payload in (
            {"ServerCommand": "CheatScript", "PlayerId": player, "ScriptName": "anything"},
            {"ServerCommand": "KickPlayer", "PlayerId": player, "Unexpected": "extra"},
            {"ServerCommand": "KickPlayer", "PlayerId": "bad;eval"},
            {"ServerCommand": "AddItemToInventory", "PlayerId": player, "ItemName": "test",
             "Quantity": -1, "Durability": 1},
            {**generic, "BroadcastType": "ServerShutdown"},
            {**generic, "BroadcastPayload": {"BroadcastDuration": 0, "LocalizedText": []}},
        ):
            self.assertNotEqual(command(payload).returncode, 0)
            self.assertFalse(captured.exists())
        stone = {"ServerCommand": "AddItemToInventory", "PlayerId": player,
                 "ItemName": "Stone", "Quantity": 1, "Durability": 1}
        for registration, message in (("none", "registration not found"),
                                      ("4369|4569", "discovery ambiguous")):
            self.mock_epmd(mq, game=registration)
            result = command(stone)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(message, result.stderr)
            self.assertFalse(captured.exists())
        self.mock_epmd(mq, admin="4369")
        for payload in (stone, generic,
                        {"ServerCommand": "KickPlayer", "PlayerId": player},
                        {"ServerCommand": "AwardXP", "PlayerId": player, "Category": "Combat", "Experience": 10},
                        {"ServerCommand": "SpawnVehicleAt", "PlayerId": player, "ClassName": "fixture", "X": 1, "Y": 2, "Z": 3, "Persistent": 0}):
            result = command(payload)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(result.stdout.strip(), "Game command submitted")
            argv = captured.read_text().splitlines()
            match = re.search(r'base64:decode\(<<"([A-Za-z0-9+/=]+)">>\)', argv[5])
            self.assertIsNotNone(match)
            outer = json.loads(base64.b64decode(match.group(1)))
            self.assertEqual(json.loads(outer["MessageContent"]), payload)
            self.assertEqual(outer["AuthToken"], "fixture_token")
            self.assertNotIn("fixture_token", result.stdout + result.stderr)
            captured.unlink()
        token.unlink()
        self.assertNotEqual(command(generic).returncode, 0)
        self.assertFalse(captured.exists())



if __name__ == "__main__":
    unittest.main()
