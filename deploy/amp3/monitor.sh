#!/bin/sh
# Install root-owned as /usr/local/libexec/dune-admin-amp3-monitor.
# Run as the AMP service account, never root. No arbitrary commands or paths.
set -eu
PATH=/usr/bin:/bin
export PATH
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
cd /
[ "$(id -u)" -ne 0 ] || exit 1
selector=$(cat /etc/dune-admin/amp3-shard)
[ "$#" -ge 2 ] || exit 2
[ "$1" = "$selector" ] || exit 2
shift
case "$selector" in
    amp3-shard-*) ;;
    *) exit 2 ;;
esac
case "$selector" in *[!a-zA-Z0-9_-]*) exit 2 ;; esac
# Optional root-owned datastore pin survives a shard name change without
# accidentally attaching to another world on the same machine.
expected=
if [ -e /etc/dune-admin/amp3-datastore ]; then
    expected=$(cat /etc/dune-admin/amp3-datastore)
    case "$expected" in /*/duneawakening) ;; *) exit 2 ;; esac
fi
datastore_for() {
    /usr/bin/podman inspect --format '{{range .Mounts}}{{if eq .Destination "/amp"}}{{.Source}}/duneawakening{{println}}{{else if eq .Destination "/amp/duneawakening"}}{{.Source}}{{println}}{{end}}{{end}}' "$1"
}
matches_datastore() {
    [ -z "$expected" ] || [ "$(datastore_for "$1")" = "$expected" ]
}
if [ "$selector" = amp3-shard-auto ]; then
    names=$(/usr/bin/podman ps --format '{{.Names}}')
    found=
    for name in $names; do
        case "$name" in amp3-shard-*) ;; *) continue ;; esac
        if matches_datastore "$name" && /usr/bin/podman exec "$name" test -d /amp/duneawakening/server/state; then
            [ -z "$found" ] || { echo "Multiple Dune shards: configure an explicit shard" >&2; exit 1; }
            found=$name
        fi
    done
    [ -n "$found" ] || { echo "No running Dune shard found" >&2; exit 1; }
    selector=$found
else
    matches_datastore "$selector" || { echo "Selected shard datastore mismatch" >&2; exit 1; }
fi
root=/amp/duneawakening/server/state/ue5-saved/Logs
case "$1" in
    pid)
        [ "$#" -eq 1 ] || exit 2
        exec /usr/bin/podman inspect --format '{{.State.Pid}}' "$selector"
        ;;
    broker-ping|broker-exchanges)
        [ "$#" -eq 2 ] || exit 2
        case "$2" in game|admin) ;; *) exit 2 ;; esac
        # Use AMP's packaged Erlang and the selected broker's own runtime
        # home. Never return cookies, environment secrets, or accept eval.
        exec /usr/bin/timeout 25s /usr/bin/podman exec "$selector" sh -c '
            m=/amp/duneawakening/extracted/mq
            action=$1
            broker=$2
            set -- "$m"/opt/erlang/lib/erlang/erts-*/bin
            [ "$#" -eq 1 ] && [ -d "$1" ] || exit 1
            export HOME="/amp/duneawakening/runtime/mq-$broker-home"
            [ -d "$HOME" ] || exit 1
            export LD_LIBRARY_PATH="$m/lib:$m/usr/lib:$m/usr/local/lib:$m/opt/openssl/lib"
            export ERL_LIBS="$m/opt/rabbitmq/plugins"
            export ERL_EPMD_PORT=4569
            export PATH="$1:$m/opt/erlang/lib/erlang/bin:$m/opt/rabbitmq/sbin:$m/opt/erlang/bin:$m/opt/openssl/bin:/usr/local/bin:/usr/bin:/bin"
            case "$action" in
                broker-ping) exec "$m/opt/rabbitmq/sbin/rabbitmq-diagnostics" -n "rabbit-$broker@localhost" -t 10 ping ;;
                broker-exchanges) exec "$m/opt/rabbitmq/sbin/rabbitmqctl" -n "rabbit-$broker@localhost" -t 10 list_exchanges name type ;;
                *) exit 2 ;;
            esac
        ' sh "$1" "$2"
        ;;
    db-port)
        [ "$#" -eq 1 ] || exit 2
        # postmaster.pid records the live server's port, not a config default.
        # Verify the recorded process is still PostgreSQL inside this shard.
        exec /usr/bin/podman exec "$selector" sh -c '
            file=/amp/duneawakening/server/state/pg/data/postmaster.pid
            pid=$(sed -n "1p" "$file") || exit 1
            port=$(sed -n "4p" "$file") || exit 1
            case "$pid" in ""|0|*[!0-9]*) exit 1 ;; esac
            case "$port" in ""|*[!0-9]*) exit 1 ;; esac
            [ "${#port}" -le 5 ] && [ "$port" -ge 1 ] && [ "$port" -le 65535 ] || exit 1
            [ "$(cat "/proc/$pid/comm")" = postgres ] || exit 1
            printf "%s\\n" "$port"
        '
        ;;
    datastore)
        [ "$#" -eq 1 ] || exit 2
        datastore_for "$selector"
        ;;
    director-asset)
        [ "$#" -eq 2 ] || exit 2
        # Only public web assets, never arbitrary paths or precompressed copies.
        case "$2" in
            *[!a-zA-Z0-9_./-]*|*..*|*//*|*/) exit 2 ;;
        esac
        case "$2" in
            Script/*.js|Stylesheet/*.css|Icons/*.css|Icons/*.svg|Icons/*.woff|Icons/*.woff2) ;;
            *) exit 2 ;;
        esac
        webroot=/amp/duneawakening/extracted/director/Tools/Battlegroups/Director/BattlegroupDirector/wwwroot
        # Resolve symlinks and ensure the target stays within the public tree.
        exec /usr/bin/podman exec "$selector" sh -c '
            root=$(readlink -f "$1") || exit 1
            file=$(readlink -f "$root/$2") || exit 1
            case "$file" in "$root"/*) ;; *) exit 1 ;; esac
            [ -f "$file" ] || exit 1
            size=$(wc -c < "$file") || exit 1
            [ "$size" -le 2097152 ] || exit 1
            exec base64 "$file"
        ' sh "$webroot" "$2"
        ;;
    director-config)
        [ "$#" -eq 1 ] || exit 2
        # Only the known config file; omit infrastructure sections, comments
        # and secret-like keys before returning anything to the dashboard.
        config=$(/usr/bin/podman exec "$selector" cat /amp/duneawakening/server/state/director_config.ini)
        printf '%s\n' "$config" | awk '
            /^[[:space:]]*\[/ {
                sec=tolower($0)
                skip=(sec ~ /database|rmq|rabbit|auth|credential|secret|token/)
                if (!skip) print
                next
            }
            /^[[:space:]]*[;#]/ {next}
            !skip && index($0,"=") {
                key=tolower(substr($0,1,index($0,"=")-1))
                if (key ~ /pass|secret|token|credential|auth|key|jwt|connectionstring/) next
                sub(/;;.*/,"")
                sub(/[[:space:]];[[:space:]].*/,"")
                sub(/[[:space:]]:[[:space:]].*/,"")
                print
            }'
        ;;
    processes)
        [ "$#" -eq 1 ] || exit 2
        # Limit output to the fields the dashboard consumes, never auth tokens.
        rows=$(/usr/bin/podman exec "$selector" ps -eo pid,args --no-headers)
        printf '%s\n' "$rows" | awk '/[D]uneSandboxServer-Linux-Shipping/ {
            if ($2 !~ /DuneSandboxServer-Linux-Shipping$/) next
            printf "%s %s", $1, $2
            for (i=3; i<=NF; i++) {
                if ($i == "DuneSandbox" && i<NF) { printf " %s %s", $i, $(i+1); i++ }
                else if ($i ~ /^-(Port|PartitionIndex)=[0-9]+$/) printf " %s", $i
            }
            printf "\n"
        }'
        ;;
    ages)
        [ "$#" -eq 2 ] || exit 2
        case "$2" in ''|*[!0-9,]*) exit 2 ;; esac
        exec /usr/bin/podman exec "$selector" ps -o pid=,etimes= -p "$2"
        ;;
    logs)
        [ "$#" -eq 1 ] || exit 2
        exec /usr/bin/podman exec "$selector" ls -1 "$root"
        ;;
    tail)
        [ "$#" -eq 2 ] || exit 2
        case "$2" in .*|*[!a-zA-Z0-9._-]*) exit 2 ;; *.log) ;; *) exit 2 ;; esac
        exec /usr/bin/podman exec "$selector" tail -n 200 -f "$root/$2"
        ;;
    *) exit 2 ;;
esac
