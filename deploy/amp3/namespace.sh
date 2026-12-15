#!/bin/sh
# Root-owned host service helper; never grant this script via dashboard sudoers.
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
[ "$(id -u)" -eq 0 ] || exit 1
amp_user=amp
selector=$(cat /etc/dune-admin/amp3-shard)
helper=/usr/local/libexec/dune-admin-amp3-monitor
resolve_pid() {
    pid=$(runuser -u "$amp_user" -- "$helper" "$selector" pid) || return 1
    case "$pid" in ''|0|*[!0-9]*) return 1 ;; esac
    [ -e "/proc/$pid/ns/net" ] || return 1
    printf '%s\n' "$pid"
}
case "${1:-}" in
    launch)
        [ "$#" -eq 3 ] || exit 2
        pid=$(resolve_pid)
        exec nsenter -t "$pid" -n -- runuser -u "$2" -- "$3"
        ;;
    proxy)
        [ "$#" -eq 1 ] || exit 2
        pid=$(resolve_pid)
        exec nsenter -t "$pid" -n -- /usr/bin/socat STDIO TCP:127.0.0.1:18080
        ;;
    recover)
        [ "$#" -eq 1 ] || exit 2
        systemctl is-active --quiet dune-admin.service || exit 0
        pid=$(resolve_pid) || exit 0
        current=$(systemctl show -p MainPID --value dune-admin.service)
        case "$current" in ''|0|*[!0-9]*) exit 0 ;; esac
        wanted=$(readlink "/proc/$pid/ns/net") || exit 0
        actual=$(readlink "/proc/$current/ns/net") || exit 0
        if [ "$wanted" != "$actual" ]; then
            systemctl restart dune-admin.service
        fi
        ;;
    *) exit 2 ;;
esac
