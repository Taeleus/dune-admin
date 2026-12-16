#!/usr/bin/python3 -I
"""Host-side AMP 3 release updater. Install as root; do not run from a writable checkout."""
import contextlib
import fcntl
import hashlib
import io
import json
import os
import pwd
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import zipfile

ROOT = Path("/usr/local/lib/dune-admin-amp3")
STATE = Path("/var/lib/dune-admin-amp3-update")
REPO = "Taeleus/dune-admin"
ASSET = "dune-admin-amp3-linux-amd64.zip"
CHANNELS = ("stable", "development")
FILES = {"dune-admin": 80 << 20, "amp3/monitor.sh": 256 << 10,
         "amp3/namespace.sh": 64 << 10, "build.json": 4096}
TAG = re.compile(r"amp3-(stable|development)-([1-9][0-9]{0,9})\Z")
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def fail(message):
    raise RuntimeError(message)


def trusted_dir(path):
    s = path.lstat()
    if not stat.S_ISDIR(s.st_mode) or s.st_uid != 0 or s.st_mode & 0o022:
        fail("unsafe updater directory")


def atomic_write(path, value):
    fd, tmp = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, "w") as f:
            f.write(value)
            f.flush()
            os.fsync(f.fileno())
        os.chmod(tmp, 0o644)
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def selected():
    p = STATE / "channel"
    value = p.read_text().strip() if p.exists() else "stable"
    if value not in CHANNELS:
        fail("invalid configured channel")
    return value


def read_url(url, limit):
    req = urllib.request.Request(url, headers={"User-Agent": "dune-admin-amp3-updater/1",
                                               "Accept": "application/vnd.github+json"})
    with OPENER.open(req, timeout=30) as response:
        data = response.read(limit + 1)
    if len(data) > limit:
        fail("release response exceeds size limit")
    return data


def release(channel):
    base = "https://api.github.com/repos/" + REPO + "/releases"
    try:
        data = json.loads(read_url(base + ("/latest" if channel == "stable" else "?per_page=100"), 4 << 20))
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return None
        raise
    rows = [data] if channel == "stable" else data
    candidates = []
    for row in rows:
        m = TAG.fullmatch(row.get("tag_name", ""))
        if not m or m[1] != channel or row.get("draft") or bool(row.get("prerelease")) != (channel == "development"):
            continue
        assets = {a["name"]: a for a in row.get("assets", [])}
        if not {ASSET, "checksums.txt"} <= assets.keys():
            continue
        candidates.append((int(m[2]), row["tag_name"]))
    return max(candidates, default=None)


def current():
    target = (ROOT / "current").resolve(strict=True)
    if target.parent != ROOT / "versions":
        fail("invalid current version path")
    trusted_dir(target)
    return json.loads((target / "build.json").read_text())


def local_info():
    installed = current()
    state = (STATE / "status").read_text().strip() if (STATE / "status").exists() else ""
    return {"channel": selected(), "current": "amp3-" + str(installed["run"]),
            "installed_channel": installed["channel"], "status": state}


def eligible(installed, candidate, channel):
    if not candidate:
        return False
    run, _ = candidate
    return run > installed['run'] or (channel == 'stable' and installed.get('channel') == 'development' and run < installed['run'])


def compatible(installed, target):
    # Missing metadata is intentionally not compatible with a downgrade.
    digest = installed.get('data_compatibility', '')
    return bool(re.fullmatch(r'[a-f0-9]{64}', digest) and digest == target.get('data_compatibility'))


def info():
    local = local_info()
    channel = local["channel"]
    installed = current()
    latest = release(channel)
    return {**local, "confirmation_protocol": 1, "latest": latest[1] if latest else "",
            "needs_update": eligible(installed, latest, channel),
            "downgrade": bool(latest and latest[0] < installed["run"] and eligible(installed, latest, channel)),
            "release_url": "https://github.com/" + REPO + "/releases/tag/" + latest[1] if latest else "",
            "message": ("No release published for this channel" if not latest else
                        "Same-channel downgrade blocked" if latest[0] < installed["run"] and not eligible(installed, latest, channel) else
                        "Older channel build; compatibility check and dashboard backup required" if latest[0] < installed["run"] else "")}


def unpack(blob, checksum, dest, tag):
    if not re.fullmatch(r"[a-fA-F0-9]{64}", checksum) or hashlib.sha256(blob).hexdigest() != checksum.lower():
        fail("release archive checksum mismatch")
    with zipfile.ZipFile(io.BytesIO(blob)) as z:
        names = z.namelist()
        if len(names) != len(set(names)):
            fail("duplicate archive entries")
        for name, limit in FILES.items():
            item = z.getinfo(name)
            mode = item.external_attr >> 16
            if item.is_dir() or stat.S_IFMT(mode) not in (0, stat.S_IFREG) or not 0 < item.file_size <= limit:
                fail("invalid archive entry")
            path = dest / name
            path.parent.mkdir(parents=True, exist_ok=True)
            data = z.read(item)
            path.write_bytes(data)
            path.chmod(0o644 if name == "build.json" else 0o755)
    build = json.loads((dest / "build.json").read_text())
    m = TAG.fullmatch(tag)
    if not m or build.get("protocol") != 1 or build.get("run") != int(m[2]) or build.get("channel") != m[1]:
        fail("release identity or updater protocol mismatch")
    with (dest / "dune-admin").open("rb") as f:
        if f.read(4) != b"\x7fELF":
            fail("invalid Linux executable")
    for name in ("monitor.sh", "namespace.sh"):
        subprocess.run(["/bin/sh", "-n", str(dest / "amp3" / name)], check=True)


def systemctl(*args, check=True):
    return subprocess.run(["/usr/bin/systemctl", *args], check=check, timeout=90,
                          stdout=subprocess.DEVNULL).returncode


def update_busy():
    p = subprocess.run(["/usr/bin/systemctl", "show", "-p", "ActiveState", "--value", "dune-admin-amp3-update.service"],
                       capture_output=True, text=True, check=True, timeout=10)
    return p.stdout.strip() not in ("inactive", "failed")


def switch(target):
    link = ROOT / ".current-next"
    link.unlink(missing_ok=True)
    link.symlink_to(target)
    os.replace(link, ROOT / "current")


def healthy():
    # Probe the actual dashboard from its namespace, without touching the game.
    for _ in range(30):
        if all(systemctl("is-active", "--quiet", unit, check=False) == 0
               for unit in ("dune-admin.service", "dune-admin-proxy.service")):
            p = subprocess.run(["/usr/bin/systemctl", "show", "-p", "MainPID", "--value", "dune-admin.service"],
                               capture_output=True, text=True, timeout=10)
            pid = p.stdout.strip()
            if pid.isdecimal() and int(pid) > 0:
                result = subprocess.run(["/usr/bin/nsenter", "-t", pid, "-n", "--", "/usr/bin/curl", "-fsS",
                                         "--max-time", "3", "http://127.0.0.1:18080/"],
                                        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5)
                if result.returncode == 0:
                    return True
        time.sleep(2)
    return False


def backup_dashboard(tag):
    # Run tar as the dashboard user, never traverse user-owned paths as root.
    # The archive (which may contain credentials) stays root-only on this host.
    user = (STATE / "dashboard-user").read_text().strip()
    if not re.fullmatch(r"[a-z_][a-z0-9_-]*", user):
        fail("invalid dashboard backup account")
    account = pwd.getpwnam(user)
    if account.pw_uid == 0 or not os.path.isabs(account.pw_dir):
        fail("invalid dashboard backup account")
    directory = STATE / "backups"
    directory.mkdir(mode=0o700, exist_ok=True)
    trusted_dir(directory)
    if directory.stat().st_mode & 0o077:
        fail("dashboard backup directory must be private")
    fd, path = tempfile.mkstemp(prefix=tag + "-", suffix=".tar.gz", dir=directory)
    try:
        with os.fdopen(fd, "wb") as output:
            subprocess.run(["/usr/sbin/runuser", "-u", user, "--", "/usr/bin/tar",
                            "-C", account.pw_dir, "-czf", "-", "--", ".dune-admin"],
                           stdout=output, stderr=subprocess.DEVNULL, check=True, timeout=180)
            output.flush()
            os.fsync(output.fileno())
        if not os.path.getsize(path):
            fail("empty dashboard backup")
    except Exception:
        os.unlink(path)
        raise
    return path


def validate_request(installed, candidate, channel, confirmation):
    if not eligible(installed, candidate, channel):
        fail("no eligible release on selected channel")
    downgrade = candidate[0] < installed["run"]
    if confirmation is None:
        if downgrade:
            fail("explicit downgrade confirmation required")
    else:
        if type(confirmation) is not dict or set(confirmation) != {"target", "current", "allow_downgrade"}:
            fail("invalid update confirmation")
        if confirmation["target"] != candidate[1] or confirmation["current"] != "amp3-" + str(installed["run"]):
            fail("release or installed version changed; check again")
        if type(confirmation["allow_downgrade"]) is not bool or confirmation["allow_downgrade"] != downgrade:
            fail("incorrect downgrade confirmation")
    return {"tag": candidate[1], "from_run": installed["run"],
            "from_channel": installed["channel"], "allow_downgrade": downgrade}


def install():
    channel = selected()
    request = json.loads((STATE / "request.json").read_text())
    tag = request["tag"]
    m = TAG.fullmatch(tag)
    installed = current()
    if not m or m[1] != channel or not eligible(installed, (int(m[2]), tag), channel):
        fail("no eligible approved release on selected channel")
    downgrade = int(m[2]) < installed["run"]
    if request.get("from_run") != installed["run"] or request.get("from_channel") != installed["channel"] or request.get("allow_downgrade") is not downgrade:
        fail("queued request no longer matches installed version or confirmation")
    # Recheck the pinned release before downloading; a removed release fails closed.
    meta = json.loads(read_url("https://api.github.com/repos/" + REPO + "/releases/tags/" + tag, 4 << 20))
    if meta.get("tag_name") != tag or meta.get("draft") or bool(meta.get("prerelease")) != (channel == "development"):
        fail("release no longer eligible")
    base = "https://github.com/" + REPO + "/releases/download/" + tag + "/"
    sums = read_url(base + "checksums.txt", 65536).decode()
    matches = [line.split()[0] for line in sums.splitlines()
               if len(line.split()) == 2 and line.split()[1] == ASSET]
    if len(matches) != 1:
        fail("release checksum missing or ambiguous")
    blob = read_url(base + ASSET, 100 << 20)
    versions = ROOT / "versions"
    trusted_dir(versions)
    old = (ROOT / "current").resolve(strict=True)
    new = versions / tag
    with tempfile.TemporaryDirectory(dir=versions) as tmp:
        stage = Path(tmp) / "bundle"
        stage.mkdir(mode=0o755)
        unpack(blob, matches[0], stage, tag)
        # Do not allow the web application to replace code executed as root.
        # Namespace changes require a separately reviewed host maintenance step.
        if (stage / "amp3/namespace.sh").read_bytes() != (old / "amp3/namespace.sh").read_bytes():
            fail("root namespace helper changed; manual operator upgrade required")
        if downgrade and not compatible(installed, json.loads((stage / "build.json").read_text())):
            fail("downgrade blocked: dashboard data compatibility differs or is unknown")
        if new.exists():
            trusted_dir(new)
            # Revalidate the already installed version against the freshly
            # downloaded, checksum-verified bundle before switching back.
            for name in FILES:
                p = new / name
                st = p.lstat()
                if not stat.S_ISREG(st.st_mode) or st.st_uid != 0 or st.st_mode & 0o022 or p.read_bytes() != (stage / name).read_bytes():
                    fail("existing staged release differs from published bundle")
        else:
            stage.rename(new)
    atomic_write(STATE / "status", "Installing " + tag)
    timer = systemctl("is-active", "--quiet", "dune-admin-amp3-recover.timer", check=False) == 0
    switched = False
    try:
        # Disarm the timer first, then wait for any in-flight recovery job
        # to stop before touching the dashboard. Stopping a timer alone
        # does not stop its triggered service.
        systemctl("stop", "dune-admin-amp3-recover.timer")
        systemctl("stop", "dune-admin-amp3-recover.service")
        systemctl("stop", "dune-admin-proxy.service", "dune-admin.service")
        if downgrade:
            backup_dashboard(tag)
        switch(new)
        switched = True
        systemctl("start", "dune-admin.service", "dune-admin-proxy.service")
        if not healthy():
            fail("new dashboard did not become healthy")
        atomic_write(STATE / "status", "Installed " + tag)
    except Exception:
        if switched:
            systemctl("stop", "dune-admin-proxy.service", "dune-admin.service", check=False)
            switch(old)
        systemctl("start", "dune-admin.service", "dune-admin-proxy.service", check=False)
        atomic_write(STATE / "status", "Update failed; previous bundle selected")
        raise
    finally:
        if timer:
            systemctl("start", "dune-admin-amp3-recover.timer", check=False)


def main():
    if os.geteuid() != 0:
        fail("root required")
    args = sys.argv[1:]
    if args not in (["check"], ["status"], ["select", "stable"], ["select", "development"], ["queue"], ["install"]):
        fail("invalid updater operation")
    # The dashboard shares the game network namespace. Resolve GitHub in the
    # host namespace; only this fixed, root-owned entry point is permitted.
    if os.readlink("/proc/self/ns/net") != os.readlink("/proc/1/ns/net"):
        os.execv("/usr/bin/nsenter", ["nsenter", "-t", "1", "-n", "--",
                                    "/usr/bin/python3", "-I", "/usr/local/libexec/dune-admin-amp3-updater", *args])
    trusted_dir(ROOT)
    trusted_dir(STATE)
    if args in (["check"], ["status"]):
        print(json.dumps(info() if args == ["check"] else local_info()))
        return
    with (STATE / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX if args == ["install"] else fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args[0] == "select":
            if update_busy():
                fail("update already running")
            atomic_write(STATE / "channel", args[1] + "\n")
            print(json.dumps({"channel": args[1]}))
        elif args == ["queue"]:
            if update_busy():
                fail("update already running")
            channel = selected()
            candidate = release(channel)
            raw = sys.stdin.read(4097)
            if len(raw) > 4096:
                fail("update confirmation too large")
            confirmation = json.loads(raw) if raw.strip() else None
            request = validate_request(current(), candidate, channel, confirmation)
            atomic_write(STATE / "request.json", json.dumps(request))
            atomic_write(STATE / "status", "Update requested: " + candidate[1])
            systemctl("start", "--no-block", "dune-admin-amp3-update.service")
            print(json.dumps({"updated": True, "version": candidate[1], "message": "Update queued; check status after dashboard restarts"}))
        else:
            install()


if __name__ == "__main__":
    try:
        main()
    except Exception as e:
        # Do not expose arbitrary release bodies, headers, or local credentials.
        print("AMP 3 updater: " + str(e), file=sys.stderr)
        if sys.argv[1:] == ["install"]:
            with contextlib.suppress(Exception):
                atomic_write(STATE / "status", "Update failed; see system journal")
        sys.exit(1)
