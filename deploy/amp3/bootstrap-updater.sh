#!/bin/bash
# One-time operator bootstrap from a trusted, checksum-verified CI artifact.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
umask 022
[[ $EUID == 0 && $# == 1 && $1 =~ ^[a-z_][a-z0-9_-]*$ ]] || { echo "Usage: sudo bash amp3/bootstrap-updater.sh DASHBOARD_USER" >&2; exit 2; }
user=$1
[[ $(id -u "$user") != 0 ]] || exit 2
cd -- "$(dirname -- "$0")/.."
sha256sum -c SHA256SUMS
root=/usr/local/lib/dune-admin-amp3
state=/var/lib/dune-admin-amp3-update
[[ ! -e "$root" && ! -L "$root" && ! -e "$state" && ! -L "$state" ]] || { echo "Updater already bootstrapped or requires operator inspection" >&2; exit 1; }
for f in /usr/local/bin/dune-admin-amp3 /usr/local/libexec/dune-admin-amp3-monitor /usr/local/libexec/dune-admin-amp3-namespace; do
    [[ -f "$f" && ! -L "$f" && $(stat -c %u "$f") == 0 ]] || { echo "Unexpected existing installation: $f" >&2; exit 1; }
done
tag=$(/usr/bin/python3 -I -c 'import json,re; b=json.load(open("build.json")); assert b["protocol"]==1 and b["channel"] in ("stable","development") and type(b["run"]) is int and 0<b["run"]<10**10; print("amp3-%s-%d"%(b["channel"],b["run"]))')
backup=$(mktemp -d /var/backups/dune-admin-updater-bootstrap.XXXXXX)
chmod 0700 "$backup"
cp -a /usr/local/bin/dune-admin-amp3 /usr/local/libexec/dune-admin-amp3-monitor /usr/local/libexec/dune-admin-amp3-namespace "$backup/"
install -d -o root -g root -m 0755 "$root/versions/$tag/amp3" "$state"
install -o root -g root -m 0755 dune-admin "$root/versions/$tag/dune-admin"
install -o root -g root -m 0644 build.json "$root/versions/$tag/build.json"
install -o root -g root -m 0755 amp3/monitor.sh "$root/versions/$tag/amp3/monitor.sh"
install -o root -g root -m 0755 amp3/namespace.sh "$root/versions/$tag/amp3/namespace.sh"
ln -s "$root/versions/$tag" "$root/current"
install -o root -g root -m 0755 amp3/updater.py /usr/local/libexec/dune-admin-amp3-updater
install -o root -g root -m 0644 amp3/dune-admin-amp3-update.service /etc/systemd/system/
printf 'stable\n' > "$state/channel"
printf '%s\n' "$user" > "$state/dashboard-user"
sudoers=$(mktemp)
trap 'rm -f "$sudoers"' EXIT
printf '%s ALL=(root) NOPASSWD: /usr/local/libexec/dune-admin-amp3-updater check, /usr/local/libexec/dune-admin-amp3-updater status, /usr/local/libexec/dune-admin-amp3-updater select stable, /usr/local/libexec/dune-admin-amp3-updater select development, /usr/local/libexec/dune-admin-amp3-updater queue\n' "$user" > "$sudoers"
visudo -cf "$sudoers"
install -o root -g root -m 0440 "$sudoers" /etc/sudoers.d/dune-admin-amp3-update
install -d -o root -g root -m 0755 /etc/systemd/system/dune-admin-proxy.service.d
printf '[Service]\nSuccessExitStatus=143\n' > /etc/systemd/system/dune-admin-proxy.service.d/90-shutdown.conf
systemctl daemon-reload
systemctl stop dune-admin-amp3-recover.timer
systemctl stop dune-admin-amp3-recover.service
systemctl stop dune-admin-proxy.service dune-admin.service
restore() {
    echo "Bootstrap failed. Restoring previous launch files from $backup" >&2
    systemctl stop dune-admin-proxy.service dune-admin.service || true
    rm -f /usr/local/libexec/dune-admin-amp3-monitor /usr/local/libexec/dune-admin-amp3-namespace
    cp -a "$backup/dune-admin-amp3-monitor" "$backup/dune-admin-amp3-namespace" /usr/local/libexec/
    cp -a "$backup/dune-admin-amp3" /usr/local/bin/dune-admin-amp3
    rm -f /etc/sudoers.d/dune-admin-amp3-update
    systemctl start dune-admin.service dune-admin-proxy.service dune-admin-amp3-recover.timer || true
}
trap 'restore; rm -f "$sudoers"' ERR
ln -sfn "$root/current/amp3/monitor.sh" /usr/local/libexec/dune-admin-amp3-monitor
ln -sfn "$root/current/amp3/namespace.sh" /usr/local/libexec/dune-admin-amp3-namespace
printf '#!/bin/sh\nexec /usr/local/libexec/dune-admin-amp3-namespace launch %s %s/current/dune-admin\n' "$user" "$root" > /usr/local/bin/dune-admin-amp3
chmod 0755 /usr/local/bin/dune-admin-amp3
systemctl daemon-reload
systemctl start dune-admin.service dune-admin-proxy.service dune-admin-amp3-recover.timer
systemctl is-active --quiet dune-admin.service
systemctl is-active --quiet dune-admin-proxy.service
sudo -u "$user" sudo -n /usr/local/libexec/dune-admin-amp3-updater status
trap - ERR
echo "Bootstrap complete. Previous launch files retained in $backup"
