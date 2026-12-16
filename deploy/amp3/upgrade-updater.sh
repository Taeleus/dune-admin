#!/bin/bash
# Operator maintenance for the root-owned updater and proxy shutdown policy.
# Run only from a trusted, checksum-verified release artifact.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
umask 077
[[ $EUID == 0 && $# == 1 && $1 =~ ^[a-z_][a-z0-9_-]*$ ]] || { echo "Usage: sudo bash amp3/upgrade-updater.sh DASHBOARD_USER" >&2; exit 2; }
user=$1
[[ $(id -u "$user") != 0 ]] || exit 2
cd -- "$(dirname -- "$0")/.."
sha256sum -c SHA256SUMS
root=/usr/local/lib/dune-admin-amp3
state=/var/lib/dune-admin-amp3-update
for directory in "$root" "$state" "$root/versions"; do
    [[ -d "$directory" && ! -L "$directory" && $(stat -c %u "$directory") == 0 ]] || exit 1
    [[ $((8#$(stat -c %a "$directory") & 0022)) == 0 ]] || exit 1
done
[[ -L "$root/current" && -f "$root/current/build.json" && -f /usr/local/libexec/dune-admin-amp3-updater && ! -L /usr/local/libexec/dune-admin-amp3-updater ]] || exit 1
grep -Fxq "exec /usr/local/libexec/dune-admin-amp3-namespace launch $user $root/current/dune-admin" /usr/local/bin/dune-admin-amp3 || { echo "Dashboard account or launcher mismatch" >&2; exit 1; }
# Refuse to replace the root updater while a job may be running.
exec 9>"$state/lock"
flock -n 9
case "$(systemctl show -p ActiveState --value dune-admin-amp3-update.service)" in inactive|failed) ;; *) echo "Updater busy" >&2; exit 1 ;; esac
backup=$(mktemp -d /var/backups/dune-admin-updater-upgrade.XXXXXX)
cp -a /usr/local/libexec/dune-admin-amp3-updater "$backup/"
if [[ -e "$state/dashboard-user" ]]; then cp -a "$state/dashboard-user" "$backup/"; fi
proxy_dir=/etc/systemd/system/dune-admin-proxy.service.d
proxy_conf=$proxy_dir/90-shutdown.conf
if [[ -e "$proxy_conf" ]]; then cp -a "$proxy_conf" "$backup/"; fi
/usr/bin/python3 -c 'import ast; from pathlib import Path; ast.parse(Path("amp3/updater.py").read_text())'
install -o root -g root -m 0755 amp3/updater.py /usr/local/libexec/dune-admin-amp3-updater.new
printf '%s\n' "$user" > "$state/dashboard-user.new"
chmod 0644 "$state/dashboard-user.new"
mv -T "$state/dashboard-user.new" "$state/dashboard-user"
mv -T /usr/local/libexec/dune-admin-amp3-updater.new /usr/local/libexec/dune-admin-amp3-updater
install -d -o root -g root -m 0755 "$proxy_dir"
printf '[Service]\nSuccessExitStatus=143\n' > "$proxy_conf.new"
chmod 0644 "$proxy_conf.new"
mv -T "$proxy_conf.new" "$proxy_conf"
if ! systemctl daemon-reload || ! sudo -u "$user" sudo -n /usr/local/libexec/dune-admin-amp3-updater status; then
    install -o root -g root -m 0755 "$backup/dune-admin-amp3-updater" /usr/local/libexec/dune-admin-amp3-updater
    if [[ -e "$backup/dashboard-user" ]]; then cp -a "$backup/dashboard-user" "$state/dashboard-user"; else rm -f "$state/dashboard-user"; fi
    if [[ -e "$backup/90-shutdown.conf" ]]; then cp -a "$backup/90-shutdown.conf" "$proxy_conf"; else rm -f "$proxy_conf"; fi
    systemctl daemon-reload || true
    echo "Updater upgrade failed; previous updater and proxy policy restored" >&2
    exit 1
fi
echo "Host updater upgraded. Previous updater retained in $backup. No services restarted."
