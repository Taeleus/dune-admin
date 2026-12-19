# AMP 3 monitoring preview

This is a Linux, rootless Podman monitoring integration for AMP 3 shard
containers. It uses the existing AMP control-plane configuration in the
dashboard. It does not implement the AMP 3 lifecycle API, modify broker
permissions or generate privileged service tokens. Online teleport is an
experimental, explicit opt-in operation using an operator-configured token.

Use an explicitly selected shard for multi-server installations. The
`amp3-shard-auto` selector is only suitable for a host dedicated to one Dune
shard: it fails on zero or multiple matching running containers, but is not
a persistent world identity.

## Prerequisites

- AMP 3 and rootless Podman with a running Dune shard.
- A separate unprivileged dashboard account (examples use `taeleus`).
- Existing local dashboard and LAN-only proxy services, or equivalent.
- A successful preview CI build for the exact commit being installed.
- A verified backup of the dashboard's data, binary and service definitions.

The helper assumes AMP's Dune container mounts the game under
`/amp/duneawakening`, including the standard log directory.
PostgreSQL and Director are accessed inside the shard network namespace.
No public port or database configuration changes are required.

## Install the helpers

Run from a trusted checkout of the preview branch on the AMP host, or from the
root of the extracted preview archive. The commands below use the checkout
layout (`deploy/amp3/`); use `amp3/` instead for the packaged artifact.
Replace the example dashboard username and shard selector if necessary.

```sh
sudo install -d -m 0755 /usr/local/libexec /etc/dune-admin
sudo install -o root -g root -m 0755 deploy/amp3/monitor.sh /usr/local/libexec/dune-admin-amp3-monitor
sudo install -o root -g root -m 0755 deploy/amp3/namespace.sh /usr/local/libexec/dune-admin-amp3-namespace
printf '%s\n' amp3-shard-auto | sudo tee /etc/dune-admin/amp3-shard >/dev/null
sudo chown root:root /etc/dune-admin/amp3-shard
sudo chmod 0644 /etc/dune-admin/amp3-shard
sudo visudo -f /etc/sudoers.d/dune-admin-amp3
```

Add just the following rule (adjust the dashboard account if required):

```text
taeleus ALL=(amp) NOPASSWD: /usr/local/libexec/dune-admin-amp3-monitor *
```

The helper enforces the root-owned shard selector and a fixed operation
allowlist. All operations are read-only except the explicitly enabled
teleport command. Arbitrary Erlang and arbitrary Podman commands are rejected. Do not grant general passwordless Podman, env, sh,
nsenter or the namespace helper to the dashboard user. Review existing
sudoers entries separately; this rule does not revoke other grants.

Validate without restarting anything:

```sh
sudo -u taeleus sudo -n -H -u amp /usr/local/libexec/dune-admin-amp3-monitor amp3-shard-auto processes
sudo -u taeleus sudo -n -H -u amp /usr/local/libexec/dune-admin-amp3-monitor amp3-shard-auto logs
sudo -u taeleus sudo -n -H -u amp /usr/local/libexec/dune-admin-amp3-monitor amp3-shard-auto datastore
```

For explicit selection, use the same exact container name in the selector
file and all commands. The datastore command reports matching bind mounts;
if none are returned, inspect the configured AMP datastore separately.

## Install a verified preview binary

Download the artifact for the intended successful Actions run, extract it
and run `sha256sum -c SHA256SUMS` from the archive root. The archive contains
the binary and matching deployment helpers.

Stop the dashboard only, not the game. Back up its binary, data directory,
launcher, proxy helper and systemd definitions before replacing them. For
the existing example installation, the dashboard data is under the
dashboard user's home directory; confirm that path before backing it up.

Install the new binary in the original executable location. In the
existing root-owned dashboard launch script, use:

```sh
#!/bin/sh
exec /usr/local/libexec/dune-admin-amp3-namespace launch taeleus /opt/dune-admin/dune-admin
```

In the existing root-owned proxy helper script, use:

```sh
#!/bin/sh
exec /usr/local/libexec/dune-admin-amp3-namespace proxy
```

Keep the existing service restart policy, LAN bind address, working
directory, and SSL_CERT_FILE environment setting. Both launch and proxy
helpers are invoked by root-owned systemd services; the dashboard binary
itself runs as the unprivileged account.

Enable recovery after checking the running service definitions and saving a backup.
The retry drop-ins preserve the existing certificate configuration and make systemd
retry indefinitely if AMP is still starting. Pin the persistent datastore when
using automatic discovery; replace the example path with the exact output of the
monitor's datastore action, verifying that it is the intended world.

```sh
printf '%s\n' /opt/cubecoders/amp3/data/Datastores/Default/EXAMPLE/duneawakening | sudo tee /etc/dune-admin/amp3-datastore >/dev/null
sudo chown root:root /etc/dune-admin/amp3-datastore
sudo chmod 0644 /etc/dune-admin/amp3-datastore
sudo install -D -m 0644 deploy/amp3/dune-admin-retry.conf /etc/systemd/system/dune-admin.service.d/90-amp3-retry.conf
sudo install -D -m 0644 deploy/amp3/dune-admin-proxy-retry.conf /etc/systemd/system/dune-admin-proxy.service.d/90-amp3-retry.conf
```

Install the matching updated monitor and namespace scripts first. Enable recovery:

```sh
sudo install -m 0644 deploy/amp3/dune-admin-amp3-recover.service /etc/systemd/system/
sudo install -m 0644 deploy/amp3/dune-admin-amp3-recover.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl restart dune-admin.service dune-admin-proxy.service
sudo systemctl enable --now dune-admin-amp3-recover.timer
```

The timer compares the dashboard's namespace with the selected shard and
restarts the dashboard and enabled LAN proxy if they differ. It also starts
an enabled but inactive proxy after a failed boot dependency. A deliberately
stopped dashboard is not started by the timer. Stop the recovery timer before
maintenance on either service; otherwise it may start the enabled proxy again.
AMP remains responsible for starting the game. While the game is stopped or
not yet launched, the dashboard may be unavailable. No game restart is
performed by the timer. Validate with a planned game restart and a planned VM
reboot; mock tests are not a substitute for a live host test.

## Live Map imagery

Hagga Basin uses the existing detailed 4096 × 4096 image served by the
Dune Layout Tools asset CDN rather than the unavailable third-party tiles.
The image already has terrain shading, so the separate depth overlay is
not used for Hagga Basin. Existing world bounds, calibration, live markers,
resource overlays and teleport coordinate conversion are unchanged.
The AMP build validates and patches the matching upstream frontend and
refreshes its JavaScript asset URLs to avoid stale browser caches. The
image is still loaded remotely by the browser; no map artwork is bundled.

## Dashboard configuration

Edit the saved server profile in the existing dashboard UI, not the old
YAML file after its initial import.

| Field | Example |
| --- | --- |
| Control | amp |
| AMP user | amp |
| Container mode | enabled |
| Container name | amp3-shard-auto (or selected shard name) |
| Runtime | podman |
| Log path | blank or standard AMP 3 log directory |
| Data root | /amp/duneawakening |
| Database host/port | 127.0.0.1:15532 |
| Director URL | http://127.0.0.1:11717 |
| Game broker | amqps://127.0.0.1:5673 |
| Admin broker | amqp://127.0.0.1:5672 |

Preserve the existing DB credentials and schema. For AMP 3, the DB port is
now discovered from the selected shard's live PostgreSQL postmaster.pid on
each new pooled connection; the saved port is not authoritative. Install the
matching monitor helper and updated dashboard retry drop-in together with the
binary. With DUNE_ADMIN_AMP3_REQUIRE_DB=1, an initial database connection
failure exits startup so systemd retries rather than leaving a nil pool.
This means the dashboard is temporarily unavailable until the DB is ready;
a later interruption on an established pool is handled by pgx reconnecting
with a fresh endpoint discovery. Test both after a real reboot.

Endpoints are examples
from the observed AMP 3 layout, not guarantees for all AMP installations.
Explicit AMQP schemes override the legacy shared TLS option. TLS certificate
and hostname verification remain enabled. AMP 3 monitoring uses the standard
log directory inside the selected container; arbitrary log paths are not
accepted by the helper.

## AMP 3 broker discovery

Inside the selected shard the helper checks the bundled epmd registry on
4369 and 4569 for the exact rabbit-game or rabbit-admin node. An empty
registry or a CLI-only registration is ignored. A missing or ambiguous
target stops delivery before publishing. The helper never retries a
command on another port.

After upgrading, check both nodes as the dashboard user (adjust the
selector if pinned to an explicit shard).

```sh
sudo -n -H -u amp /usr/local/libexec/dune-admin-amp3-monitor amp3-shard-auto broker-ping game
sudo -n -H -u amp /usr/local/libexec/dune-admin-amp3-monitor amp3-shard-auto broker-ping admin
```

A successful ping verifies CLI connectivity, not game delivery. Check
inventory before retrying failed kits. Manual override resends all items.

## Broker authentication

The upstream direct AMQP notification publisher requires a valid broker
username/password. The current preview does not assume that any AMP or
Funcom service JWT is a supported credential, nor does it provision users
in an HTTP-authenticated broker.

Use a credential authorized for the target broker by the server operator.
With that credential in the `BROKER_USER` and `BROKER_PASS` environment
variables, the binary's new `-check-brokers` mode performs an AMQP login
without publishing, consuming or altering queues. Run it in the game
network namespace with the same certificate bundle as the service; use
a shell timeout and explicit endpoint schemes. Test one endpoint at a
time if the brokers have different credentials. Keep credentials out of
command lines, logs and shell history.

Until an actual authenticated connection succeeds, leave optional broker
features unconfigured. Player counts in the dashboard also use PostgreSQL
and Director metadata, so basic player monitoring does not require AMQP.

## Experimental online teleport (opt-in)

The existing Players and Live Map teleport routes support AMP 3 through its
authenticated, bundled game-broker CLI. Only TeleportTo and TeleportToExact
are allowed. No raw expression or arbitrary command is accepted from the web
application. Dashboard authentication and the existing Players write
capability are required. Player presence must be confirmed on the selected
server. Offline teleport is deliberately not enabled for AMP 3 in this
preview; there is no database-write fallback.

The server operator must enable the game's notification command subsystem
and supply the matching **authorized server-command token** from the AMP
managed server configuration. Do not use a Funcom self-host token, FLS login
JWT, or RabbitMQ password as a substitute. Never copy a token into Git, chat,
or a command line. The configuration must be persistent through AMP; this
preview does not change it. If there is no documented/authorized setting
in the installed AMP build, leave teleport disabled.

Store the matching token locally in /etc/dune-admin/amp3-command-token
as a root-owned regular file, group set to the AMP service account's
primary group, mode 0640. The file must contain a single newline-terminated
token of 1–128 ASCII letters, digits, underscores or hyphens. This file is
read by the helper as amp, not by the dashboard. The existing datastore
pin is required with amp3-shard-auto. Remove the token file to disable
the new command immediately.

The helper reconstructs the existing Dune Admin command envelope using
the configured token and fixed routing; the broker CLI submission is
bounded and does not print the payload. It does not prove that the game
accepted or executed the command. The UI reports submission, not
completion. Test only on your own online character, on safe ground
within the same map, then confirm actual movement before enabling for
other administrators. Do not automatically retry ambiguous submissions.
Direct AMQP authentication remains a separate integration.

## Validation and rollback

Check server rows, logs, Director metadata and the Players page with a real
player connected. Readiness remains conservative rather than equating a
running process with a game-ready partition. Test namespace recovery
during a planned AMP restart.

If anything fails, return the saved profile to local mode, disable the
recovery timer, remove the two 90-amp3-retry.conf drop-ins and the optional
amp3-datastore pin if reverting to the earlier helper, stop the dashboard and restore its backed-up binary,
data, launch scripts and service definitions. Reload systemd and restart
the original dashboard and proxy. Do not restore the game database.

Do not use the upstream self-updater on a custom preview installation.


## In-app updates and channel switching

The AMP 3 build uses this fork's versioned GitHub Releases rather than the
upstream binary-only updater. Settings → Advanced selects Stable or Development;
the Settings footer checks the selected channel and installs the exact version
the owner confirms. Stable releases are explicitly promoted; CI-passed feature
branch builds are published as Development prereleases. Selecting a channel
does not install anything.

For a new versioned installation, use the checksum-verified release bundle and
`sudo bash amp3/bootstrap-updater.sh DASHBOARD_USER`. On an installation
already bootstrapped with the original updater (build 82/83), instead run
`sudo bash amp3/upgrade-updater.sh DASHBOARD_USER` from the new verified
bundle. This is a one-time host maintenance operation: it updates the root-owned
updater and records the dashboard account, without restarting the game or
dashboard. Do not run the bootstrap script twice. The old UI can then install
the new Development build as a normal forward update. New installations and
subsequent updates use the explicit version confirmation protocol.

The updater allows a lower build number only when returning from Development
to Stable, with explicit confirmation of the installed and target versions.
It checks the dashboard persistence compatibility fingerprint in both release
bundles, requires matching metadata, and backs up the default local
`~/.dune-admin` directory while the dashboard is stopped. Backups are stored
under `/var/lib/dune-admin-amp3-update/backups`, root-only, and may contain
credentials. Nondefault config or database locations require separate operator
backup and review. The fingerprint is a conservative guard, not proof of
backward compatibility; maintainers must bump the persistence epoch for
otherwise untracked format or migration changes. Older builds without the
fingerprint are ineligible for downgrades.

Application and AMP monitoring helper switch together. A previously installed
bundle is revalidated against the published checksummed archive before reuse.
On failed health checks the previous bundle is selected again. Automatic
rollback does not restore dashboard data; the private backup is retained for
operator review. AMP and the game database are never restarted or restored
by this updater. Root updater/namespace changes still require host maintenance.
Release checksums detect transfer corruption but are not independent signatures.

### Release qualification

Before merging the AMP 3 feature branch into the fork's default branch:
verify an actual forward update, select a qualified Stable release, install a
newer Development build, return to the older Stable build, and switch forward
again. Verify the dashboard version, service status, database connectivity,
broadcast and teleport after each switch. Verify unattended VM recovery and
review rollback behavior in a disposable test installation. CI mocks alone
are not live qualification.

A maintainer may explicitly promote a tested commit before the default branch
contains this workflow by pushing a lightweight tag
`amp3-promote-<full-commit-sha>` pointing at that exact commit. The workflow
rebuilds and tests it, then publishes the numbered Stable release. After the
workflow is on main, manual workflow dispatch from main can also publish Stable.
Never promote unqualified commits or move an already published tag.

### Host updater shutdown fix

When upgrading from the original host updater, run the checksum-verified
`amp3/upgrade-updater.sh DASHBOARD_USER` again from the corrected release.
This installs the updated root-owned updater and a persistent proxy drop-in
(`SuccessExitStatus=143`), then reloads systemd without restarting services.
The script preserves the prior updater and drop-in in a private host backup.
The updater now stops the recovery timer, then its in-flight oneshot service,
then the dashboard and LAN proxy, in that order. It restores the recovery timer
if it was active before the update. This prevents the recovery task from racing
an intentional dashboard shutdown. No AMP or game service is stopped.
