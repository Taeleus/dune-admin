#!/bin/sh
# Install root-owned as /usr/local/libexec/dune-admin-amp3-monitor.
# Run as the AMP service account, never root. Only fixed operations and paths.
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
    broker-ping|broker-exchanges|broker-teleport|broker-command)
        action=$1
        case "$action" in
            broker-teleport|broker-command)
                case "$action" in
                    broker-teleport) [ "$#" -eq 7 ] || exit 2 ;;
                    broker-command) [ "$#" -eq 3 ] || exit 2 ;;
                esac
                [ "$2" = game ] || exit 2
                [ "$(cat /etc/dune-admin/amp3-shard)" != amp3-shard-auto ] || [ -n "$expected" ] || exit 1
                # A host operator must provision the matching game command token.
                # Never read a running service's secrets or use a default token.
                token_file=/etc/dune-admin/amp3-command-token
                [ -f "$token_file" ] && [ ! -L "$token_file" ] &&
                    [ "$(stat -c '%u:%a' "$token_file")" = 0:640 ] &&
                    [ -r "$token_file" ] || {
                    echo "AMP 3 teleport disabled: operator command token not configured" >&2
                    exit 1
                }
                ;;
            *)
                [ "$#" -eq 2 ] || exit 2
                case "$2" in game|admin) ;; *) exit 2 ;; esac
                ;;
        esac
        # Use AMP's packaged Erlang and each broker's own runtime home.
        # Only these operations are available; callers cannot supply Erlang.
        broker_script='
            set -eu
            m=/amp/duneawakening/extracted/mq
            action=$1
            broker=$2
            shift 2
            erts_bin=
            for erts in "$m"/opt/erlang/lib/erlang/erts-*/bin; do
                [ -d "$erts" ] && [ -z "$erts_bin" ] || exit 1
                erts_bin=$erts
            done
            export HOME="/amp/duneawakening/runtime/mq-$broker-home"
            [ -d "$HOME" ] || exit 1
            export LD_LIBRARY_PATH="$m/lib:$m/usr/lib:$m/usr/local/lib:$m/opt/openssl/lib"
            export ERL_LIBS="$m/opt/rabbitmq/plugins"
            export PATH="$erts_bin:$m/opt/erlang/lib/erlang/bin:$m/opt/rabbitmq/sbin:$m/opt/erlang/bin:$m/opt/openssl/bin:/usr/local/bin:/usr/bin:/bin"
            # AMP may leave an old EPMD running after a restart. Select by
            # registration, never by an open port or by replaying a command.
            # Keep stdin for the command envelope or teleport token.
            selected=
            for port in 4369 4569; do
                names=$(ERL_EPMD_PORT="$port" "$erts_bin/epmd" -port "$port" -names </dev/null 2>&1) || continue
                while IFS= read -r line; do
                    case "$line" in
                        "name rabbit-$broker at port "[0-9]*)
                            if [ -n "$selected" ]; then
                                echo "AMP 3 broker discovery ambiguous" >&2
                                exit 1
                            fi
                            selected=$port
                            ;;
                    esac
                done <<NODES
$names
NODES
            done
            if [ -z "$selected" ]; then
                echo "AMP 3 broker registration not found" >&2
                exit 1
            fi
            export ERL_EPMD_PORT="$selected"
            case "$action" in
                broker-ping) exec "$m/opt/rabbitmq/sbin/rabbitmq-diagnostics" -n "rabbit-$broker@localhost" -t 10 ping ;;
                broker-exchanges) exec "$m/opt/rabbitmq/sbin/rabbitmqctl" -n "rabbit-$broker@localhost" -t 10 list_exchanges name type ;;
                broker-command)
                    [ "$#" -eq 0 ] && [ "$broker" = game ] || exit 2
                    IFS= read -r envelope || exit 2
                    case "$envelope" in ""|*[!a-zA-Z0-9+/=]*) exit 2 ;; esac
                    [ "${#envelope}" -le 65536 ] || exit 2
                    msgid="dune-admin-command-$(date +%s)-$"
                    expr=$(printf '"'"'Outer = base64:decode(<<"%s">>), XName = rabbit_misc:r(<<"/">>, exchange, <<"heartbeats">>), X = rabbit_exchange:lookup_or_die(XName), P = {list_to_atom("P_basic"), <<"Content">>, undefined, [], undefined, undefined, undefined, undefined, undefined, <<"%s">>, undefined, undefined, <<"fls">>, <<"fls_backend">>, undefined}, Content = rabbit_basic:build_content(P, Outer), {ok, Msg} = rabbit_basic:message(XName, <<"notifications">>, Content), rabbit_queue_type:publish_at_most_once(X, Msg).'"'"' "$envelope" "$msgid")
                    if "$m/opt/rabbitmq/sbin/rabbitmqctl" -n rabbit-game@localhost -t 10 eval "$expr" >/dev/null 2>&1; then
                        echo "Game command submitted"
                    else
                        echo "Game command submission failed; delivery unknown" >&2
                        exit 1
                    fi
                    ;;
                broker-teleport)
                    [ "$#" -eq 5 ] && [ "$broker" = game ] || exit 2
                    case "$1" in TeleportTo|TeleportToExact) ;; *) exit 2 ;; esac
                    # FLS account IDs are opaque. Preserve the exact value;
                    # reject JSON/shell metacharacters and bound the length.
                    case "$2" in ""|*[!a-zA-Z0-9_.:@+/=-]*) exit 2 ;; esac
                    [ "${#2}" -le 128 ] || exit 2
                    for coordinate in "$3" "$4" "$5"; do
                        case "$coordinate" in ""|*[!0-9.-]*) exit 2 ;; esac
                        printf "%s\n" "$coordinate" | awk '"'"'BEGIN {ok=0} /^-?(0|[1-9][0-9]*)(\.[0-9]+)?$/ {if (length($0)<=32 && $0+0>=-1000000000 && $0+0<=1000000000) ok=1} END {exit !ok}'"'"' || exit 2
                    done
                    IFS= read -r token || exit 2
                    case "$token" in ""|*[!a-zA-Z0-9_-]*) exit 2 ;; esac
                    [ "${#token}" -le 128 ] || exit 2
                    # Exact legacy game-command schema, with only validated fields.
                    # The game itself still validates its operator-configured token.
                    envelope=$(printf "%s" "{\"Version\":2,\"AuthToken\":\"$token\",\"MessageContent\":\"{\\\"ServerCommand\\\":\\\"$1\\\",\\\"PlayerId\\\":\\\"$2\\\",\\\"X\\\":$3,\\\"Y\\\":$4,\\\"Z\\\":$5}\"}" | base64 | tr -d "\n")
                    [ -n "$envelope" ] || exit 1
                    msgid="dune-admin-teleport-$(date +%s)-$"
                    expr=$(printf '"'"'Outer = base64:decode(<<"%s">>), XName = rabbit_misc:r(<<"/">>, exchange, <<"heartbeats">>), X = rabbit_exchange:lookup_or_die(XName), P = {list_to_atom("P_basic"), <<"Content">>, undefined, [], undefined, undefined, undefined, undefined, undefined, <<"%s">>, undefined, undefined, <<"fls">>, <<"fls_backend">>, undefined}, Content = rabbit_basic:build_content(P, Outer), {ok, Msg} = rabbit_basic:message(XName, <<"notifications">>, Content), rabbit_queue_type:publish_at_most_once(X, Msg).'"'"' "$envelope" "$msgid")
                    # Do not echo the expression or CLI error containing its payload.
                    if "$m/opt/rabbitmq/sbin/rabbitmqctl" -n rabbit-game@localhost -t 10 eval "$expr" >/dev/null 2>&1; then
                        printf "%s\n" "Teleport command submitted"
                    else
                        echo "Teleport broker submission failed; delivery unknown" >&2
                        exit 1
                    fi
                    ;;
                *) exit 2 ;;
            esac
        '
        if [ "$action" = broker-command ]; then
            # Validate the exact command schema independently of the dashboard.
            # No caller-supplied Erlang, exchange, routing key or token.
            envelope=$(/usr/bin/python3 -I - "$3" "$token_file" <<'PY'
import base64
import json
import math
import re
import sys

def require(ok):
    if not ok:
        raise ValueError("invalid game command")

def integer(v, low, high):
    return type(v) is int and low <= v <= high

def number(v, low, high):
    return type(v) in (int, float) and low <= v <= high and math.isfinite(v)

def string(v, limit, empty=False):
    return isinstance(v, str) and (empty or bool(v)) and len(v) <= limit and not any(ord(c) < 32 for c in v)

def keys(obj, required, optional=()):
    require(type(obj) is dict and set(required) <= obj.keys() <= set(required) | set(optional))

try:
    require(len(sys.argv[1]) <= 32768)
    d = json.loads(base64.b64decode(sys.argv[1], validate=True))
    require(type(d) is dict)
    cmd = d.get("ServerCommand")
    if cmd == "ServiceBroadcast":
        keys(d, ("ServerCommand", "BroadcastType", "BroadcastPayload"))
        require(d["BroadcastType"] == "Generic")
        p = d["BroadcastPayload"]
        keys(p, ("BroadcastDuration", "LocalizedText"))
        require(integer(p["BroadcastDuration"], 1, 600))
        texts = p["LocalizedText"]
        require(type(texts) is list and 1 <= len(texts) <= 16)
        for t in texts:
            keys(t, ("Key", "Title", "Body"))
            require(string(t["Key"], 64, True) and string(t["Title"], 256, True) and string(t["Body"], 2000))
    else:
        schemas = {
            "KickPlayer": (),
            "CleanPlayerInventory": (),
            "ResetProgression": (),
            "UpdateAllWaterFillables": ("WaterAmount",),
            "AwardXP": ("Category", "Experience"),
            "SkillsSetUnspentSkillPoints": ("SkillPoints",),
            "SkillsSetModuleLevel": ("Module", "Level"),
            "AddItemToInventory": ("ItemName", "Quantity", "Durability"),
            "SpawnVehicleAt": ("ClassName", "X", "Y", "Z", "Persistent"),
        }
        require(cmd in schemas)
        keys(d, ("ServerCommand", "PlayerId") + schemas[cmd],
             ("Rotation", "TemplateName", "Faction") if cmd == "SpawnVehicleAt" else ())
        require(isinstance(d["PlayerId"], str) and re.fullmatch(r"[A-Za-z0-9_.:@+/=-]{1,128}", d["PlayerId"]))
        for k in ("WaterAmount", "Experience", "SkillPoints", "Level", "Quantity"):
            if k in d:
                require(integer(d[k], 1 if k in ("Quantity", "WaterAmount") else 0, 2147483647))
        for k in ("Category", "Module", "ItemName", "ClassName", "TemplateName", "Faction"):
            if k in d:
                require(string(d[k], 512))
        for k in ("X", "Y", "Z", "Rotation"):
            if k in d:
                require(number(d[k], -1e9, 1e9))
        if "Durability" in d:
            require(number(d["Durability"], 0, 1))
        if "Persistent" in d:
            require(number(d["Persistent"], 0, 1) and d["Persistent"] in (0, 1))
    with open(sys.argv[2], encoding="ascii") as f:
        token = f.read(130).rstrip("\n")
    require(re.fullmatch(r"[A-Za-z0-9_-]{1,128}", token))
    outer = {"Version": 2, "AuthToken": token, "MessageContent": json.dumps(d, ensure_ascii=True, allow_nan=False, separators=(",", ":"))}
    print(base64.b64encode(json.dumps(outer, separators=(",", ":")).encode()).decode())
except (ValueError, TypeError, KeyError, OSError, OverflowError):
    sys.exit("Invalid or unsupported game command")
PY
            ) || exit 2
            printf '%s\n' "$envelope" | /usr/bin/timeout 25s /usr/bin/podman exec -i "$selector" sh -c "$broker_script" sh "$action" game
            exit $?
        fi
        if [ "$action" = broker-teleport ]; then
            exec /usr/bin/timeout 25s /usr/bin/podman exec -i "$selector" sh -c "$broker_script" sh "$@" < /etc/dune-admin/amp3-command-token
        fi
        exec /usr/bin/timeout 25s /usr/bin/podman exec "$selector" sh -c "$broker_script" sh "$@"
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
