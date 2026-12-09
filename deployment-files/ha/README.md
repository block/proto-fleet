# Proto Fleet HA profile

This profile installs the fixed three-host active/passive topology from a
packaged release.

The default endpoint is a LAN virtual IP. For routed hosts behind a separately
provisioned HTTPS load balancer, use the [external endpoint profile](external-endpoint.md).
Both profiles use the same database replication, runtime lease, and request fencing.

The topology is:

- `ha-a` and `ha-b`: Fleet, a loopback-only Grafana sidecar, PostgreSQL + TimescaleDB managed by Patroni, and etcd;
- `ha-c`: etcd witness only;
- one stable LAN IPv4 address per host;
- one unused LAN IPv4 address shared by keepalived on `ha-a` and `ha-b`;
- host networking on PostgreSQL `5432`, Patroni `8008`, and etcd `2379`/`2380`.

Node joins, certificate rotation, and rollback are intentionally deferred.
For a database restore with a rebuilt etcd cluster, follow the
[Fleet lease recovery procedure](etcd-maintenance.md#recover-the-fleet-lease-after-an-etcd-rebuild).

Release bundles include the `fleet-ha` host utility in this directory. From a
source checkout, build the same binary with:

```bash
go build -o deployment-files/ha/fleet-ha ./server/cmd/fleet-ha
```

## Network contract

Patroni publishes the primary's PostgreSQL and REST addresses in etcd. Fleet
compares those addresses with the server reached through its PostgreSQL
connection, so every service must use the same host LAN address.

Use `network_mode: host` with no published-port remapping. Only each host's
stable LAN address is supported.

## Install

The installer targets dedicated apt/systemd hosts on amd64 or arm64 with a
4096-byte page size and the base `sudo`, `curl`, and `iproute2` packages:

- Debian 12 or 13
- Ubuntu 22.04 or 24.04
- 64-bit Raspberry Pi OS based on Debian 12 or 13
- Debian or Ubuntu derivatives whose reported release codename is available
  from Docker's corresponding package repository

Other apt/systemd distributions fall back to Docker's Debian repository using
their reported release codename. Installation stops if Docker does not publish
that suite. RPM-based, non-systemd, and 32-bit hosts are not supported.

Before starting, reserve each node's IPv4 address in DHCP and exclude the VIP
from the DHCP pool. Hosts may mix `amd64` and `arm64`; each host downloads the
correct artifact for its architecture and the installer pins every node to the
same release.

Fork releases use the publishing repository embedded in the release. Use the
`install.sh` asset published with the fork's release. The prepared
host bundles and printed peer commands carry that repository with the exact
version and commit. Upgrades retain the protected host updater source; they
cannot change repositories. See [release repository rules](../README.md#release-repositories-and-forks).

### 1. Prepare and install `ha-a`

From the operator machine, run the public installer on `ha-a`. Replace the SSH
destination with the user and address for that host:

```bash
ssh -A -t admin@10.40.0.11 'curl -fsSL https://fleet.proto.xyz/install.sh | sudo --preserve-env=SSH_AUTH_SOCK bash -s -- --ha'
```

`-A` forwards the operator's SSH agent, and `--preserve-env=SSH_AUTH_SOCK`
makes it available to the peer checks after `sudo`. Normal password and
host-key prompts still work when the agent has no applicable key.

The HA installer persists the same deployment feature flags used by the
standalone profile. `ENABLE_BETA_ALERTS` defaults to `true` for HA so the
failover-readiness alert remains enabled; `ENABLE_SYSTEM_MONITORING` and
`ENABLE_TRACING` default to `false`. To override them, export the selected
`ENABLE_*` values before `sudo` and add them to `--preserve-env`. Tracing also
requires `DD_API_KEY` to be preserved. To keep that secret out of command
history and process arguments, open an interactive shell on `ha-a` and read it
without echo before starting the installer:

```bash
ssh -A -t admin@10.40.0.11
read -rsp 'Datadog API key: ' DD_API_KEY < /dev/tty && printf '\n'
export ENABLE_TRACING=true DD_API_KEY
curl -fsSL https://fleet.proto.xyz/install.sh | sudo --preserve-env=SSH_AUTH_SOCK,ENABLE_TRACING,DD_API_KEY bash -s -- --ha
unset DD_API_KEY
```

The public installer removes the preserved key from its exported environment
before running any setup or download subprocesses. It exposes the captured
value only to `fleet-ha`, which immediately moves it into the protected
in-memory deployment profile and clears its own environment before host work.

For a non-US1 Datadog account, preserve `DD_SITE` too. HA accepts Datadog's
published site parameters: `datadoghq.com`, `us3.datadoghq.com`,
`us5.datadoghq.com`, `datadoghq.eu`, `ap1.datadoghq.com`,
`ap2.datadoghq.com`, `uk1.datadoghq.com`, `ddog-gov.com`, and
`us2.ddog-gov.com`.

The installer validates these values before changing the hosts and records
them in the protected `/etc/proto-fleet/ha/fleet.env`. Host updates reuse that
file, so every stop, preflight, and restart uses the same overlays. Setting
`ENABLE_BETA_ALERTS=false` also disables the HA readiness
Grafana sidecar; `fleet-ha status` remains the authoritative readiness check.

`HTTP_TRUSTED_PROXY_CIDRS` is also captured by HA installation and
`prepare-external`, persisted in `fleet.env`, and preserved by updates. Omit it
for packaged nginx's loopback-only default; behind a load balancer include
loopback and the exact load-balancer subnet CIDRs. See
[HTTP ingress security](../README.md#http-ingress-security). Upgrade both hosts
to a release supporting this key before adding it to existing `fleet.env` files:
older HA tools reject unknown keys. Setting the process environment on
`fleet-ha update` does not change installed configuration.

Fleet does not use `AUTH_CLIENT_SECRET_KEY`, and HA installation does not write
it to `fleet.env`. An update keeps the key in a `fleet.env` file that an older
release wrote, and the HA tools accept the key there. Older releases require the
key with a value of 32 characters or more. Thus, do not remove the key from an
existing `fleet.env` file while a rollback to an older release is possible.
Before rolling back a cluster that has no key to an older release, add the key
to both hosts' `fleet.env` files.

Fleet API uses an 8-second timeout for telemetry polls by default. To set a
different timeout, specify a positive duration in `TELEMETRY_METRIC_TIMEOUT`.
For an existing deployment, upgrade both hosts before adding the setting to
their protected `fleet.env` files. Apply the change through the controlled
HA restart workflow. Remove the setting before a rollback to an older release.

Operational runtime metrics are off by default. HA installation and
`prepare-external` accept `FLEET_RUNTIME_METRICS_ENABLED=true` or `false` and
persist it in `/etc/proto-fleet/ha/fleet.env`. Before enabling, check that
`127.0.0.1:9090` is available on both Fleet hosts (for example, with
`sudo ss -ltnp 'sport = :9090'`). The HA profile uses this fixed host-network
port; a bind failure prevents Fleet startup. Free the port or set the flag to
`false` and use the controlled HA restart workflow to recover.
Upgrade both hosts to a release supporting this key before adding it to their
`fleet.env` files. Before rolling back to an older release, remove the key from
both hosts' files; older HA tools reject unknown keys. See
[runtime metrics](../../docs/runtime-metrics.md) for the collector contract.

Committed telemetry freshness tracking is off by default. HA installation and
`prepare-external` accept `TIMESCALEDB_TRACK_TELEMETRY_FRESHNESS=true` or `false`,
persist it in `/etc/proto-fleet/ha/fleet.env`, and pass it to the API container.
For interactive installation, export the value on `ha-a` and preserve it through
`sudo`, as in the tracing example above:

```bash
export TIMESCALEDB_TRACK_TELEMETRY_FRESHNESS=true
curl -fsSL https://fleet.proto.xyz/install.sh | sudo --preserve-env=SSH_AUTH_SOCK,TIMESCALEDB_TRACK_TELEMETRY_FRESHNESS bash -s -- --ha
```

Updates preserve the installed value. For an existing deployment, upgrade both
hosts to a release supporting this key before adding it to each host's
`fleet.env`; older HA tools reject unknown keys. Before rolling back to a release
that does not support the key, remove it from both hosts' `fleet.env` files.
Apply configuration changes through the normal controlled HA restart workflow.
See the [telemetry freshness rollout order](../../docs/telemetry-freshness.md)
for tracking, observer, and notification prerequisites. All serving Fleet Nodes must
support observation-age reporting before enabling freshness notifications.
Tracking alone does not install the independent observer or enable its alerts;
disabling tracking freezes watermarks rather than establishing healthy telemetry.

Market data is off by default. HA installation and `prepare-external` also
capture the `MARKET_DATA_*` settings documented in [market data](../../docs/market-data.md),
including the CoinGecko paid-plan API key, and persist them in the protected
`fleet.env` on both Fleet hosts. To enable it during interactive installation,
read the key without echo and preserve the settings through `sudo`:

```bash
read -rsp 'CoinGecko paid-plan API key: ' MARKET_DATA_COINGECKO_API_KEY < /dev/tty && printf '\n'
export MARKET_DATA_ENABLED=true MARKET_DATA_COINGECKO_API_KEY
curl -fsSL https://fleet.proto.xyz/install.sh | sudo --preserve-env=SSH_AUTH_SOCK,MARKET_DATA_ENABLED,MARKET_DATA_COINGECKO_API_KEY bash -s -- --ha
unset MARKET_DATA_COINGECKO_API_KEY
```

The installer captures and clears this key from its exported environment using
the same handling as the Datadog key. Preserve any optional refresh/provider
settings through `sudo` too. For an existing deployment, upgrade both hosts to
a release supporting these keys before adding them to each host's `fleet.env`;
updates reuse that file. Only the active host serves market-data requests and
refreshes its on-demand cache.

System monitoring is configured on both database hosts, but its runtime job
runs only on the host that currently owns Fleet. This keeps the shared metric
series single-writer while preserving monitoring across failover. Its disk
gauge watches the active host's filesystem containing `/var/lib/proto-fleet/ha`.

The wizard asks for the `ha-b` address, `ha-c` address, VIP, and the SSH
username shared by the peer hosts. It derives `ha-a`'s local address and
interface, validates the release and all three addresses, and shows the
topology and planned host changes. Type `INSTALL` to authorize the cluster
installation.

Before changing `ha-a`, the installer proves that it can connect to both peers
using the invoking operator's normal SSH identity. It then transfers a
role-scoped bundle to each peer, installs `ha-a`, and prints the two commands
needed to finish the cluster. It never copies release archives or SSH keys
between hosts.

### 2. Install `ha-b` and `ha-c`

Run the first command printed by `ha-a` to install `ha-b`, then run the second
to install `ha-c`. Each command downloads and verifies the architecture-specific
artifact for the exact release selected by `ha-a`, then consumes the prepared
bundle already on that host. No extra confirmation or configuration editing is
required.

The database-node commands return after the local HA service has started; the
cluster keeps converging under systemd as the remaining nodes join. The
`ha-c` command returns after Fleet is active and reachable through the VIP.

### 3. Trust the public service CA

When `ha-a` creates the cluster, it prints the SHA-256 fingerprint of the
public service CA. After `ha-c` proves that the VIP is ready, it prints commands
like these for the operator machine:

```bash
curl --insecure --fail --noproxy '*' --output proto-fleet-ha-service-ca.download https://10.40.0.50/proto-fleet-ha-service-ca.crt
openssl x509 -in proto-fleet-ha-service-ca.download -out proto-fleet-ha-service-ca.crt
rm proto-fleet-ha-service-ca.download
openssl x509 -in proto-fleet-ha-service-ca.crt -noout -fingerprint -sha256
```

The initial download permits the cluster's private CA only for this request.
Compare the displayed fingerprint with the value from the authenticated
`ha-a` session before importing `proto-fleet-ha-service-ca.crt` into a browser
or operating-system trust store. Import only that canonical certificate. The
VIP exposes no private key or service credential, and the installer does not
modify client trust stores.

### Installer behavior and failure handling

The installer verifies the official archive checksum before executing the
packaged HA binary. Before changing the host, it checks the packaged
entrypoints, Linux platform, apt/systemd prerequisites, architecture, page
size, network identity and routes, free ports, empty data paths, and the exact
host secret file set. A 16K-page host is rejected with instructions to boot a
4K-page kernel and retry after reboot.

The host must be dedicated to Proto Fleet HA. A complete, unused Docker Engine
with compatible Compose v2 can be reused; existing images, volumes, networks,
and cache are allowed. Existing containers, custom Docker configuration,
configured or active keepalived, previous Proto Fleet paths or
units, occupied HA ports, and a claimed VIP are rejected. Missing supported
packages are installed. Unrelated nftables tables are preserved.

The installer uses `sudo` for privileged work and does not change Docker group
membership. It installs Docker from Docker's official Debian or Ubuntu
repository plus the HA networking packages, then installs the release at
`/opt/proto-fleet/deployment`, configuration at `/etc/proto-fleet/ha`, and data
at `/var/lib/proto-fleet/ha`. Docker requires the HA firewall unit, and Docker
restarts propagate through the role-aware HA service before keepalived can
return. That service starts etcd, then Patroni, Fleet, and Grafana on `ha-a` and `ha-b`.
keepalived is enabled only on those two Fleet hosts and remains ineligible for
the VIP until local active health passes. The witness starts etcd only.
Only allowlisted host secret files are installed. A successful peer install
consumes its prepared host bundle. The one-time etcd root password is removed
from `/etc/proto-fleet/ha` after authentication is enabled. Keep the separately
exported administrator credential in encrypted off-host storage; see
[credential recovery and capacity maintenance](etcd-maintenance.md#administrator-credential).

If installation fails after changing the host, its inputs are retained
for diagnosis. The installer intentionally has no resume or rollback state
machine. An interrupted install may require reimaging the dedicated host and
running the guided install again.

`ha-a` waits for etcd quorum before enabling authentication. The other hosts
wait for that one-time bootstrap before continuing. Once a host's systemd
service starts, it remains enabled while missing peers converge. If the SSH
session is interrupted, reconnect and use
`sudo systemctl status proto-fleet-ha.service` and
`sudo journalctl -u proto-fleet-ha.service` to observe convergence. Once a
database host is ready, use
`sudo /opt/proto-fleet/deployment/ha/fleet-ha status /etc/proto-fleet/ha/node.env`
for the cluster check. The profile requires a trusted L2 segment; its host
firewall restricts HA ports and VRRP to the fixed peer addresses. Bootstrap
fails closed if the cluster already contains one of the HA roles or users.

The Docker repository setup follows the official instructions for
[Debian](https://docs.docker.com/engine/install/debian/),
[Ubuntu](https://docs.docker.com/engine/install/ubuntu/), and
[64-bit Raspberry Pi OS](https://docs.docker.com/engine/install/raspberry-pi-os/).

### WAL retention during a host outage

New clusters retain an absent member's replication slot for 12 hours
(`member_slots_ttl: 12h`), instead of Patroni's 30-minute default. While the
slot exists, PostgreSQL retains the WAL needed by that member to catch up.
After the timeout, Patroni can drop the slot and PostgreSQL can recycle that
history; a returning member may then need its database replica rebuilt.

This is an outage recovery window, not a rolling WAL archive. Disk usage grows
with writes while the replica is absent. Budget for 12 hours of peak WAL
generation on each database host and monitor free space: the profile does not
cap slot-retained WAL, so a busy or stalled replica can consume more space.

Existing clusters keep their configuration in etcd; changing the bootstrap
template or updating Fleet does not change that configuration. Apply the
setting once from either database host:

```bash
sudo docker exec -u postgres proto-fleet-ha-patroni-1 \
  patronictl -c /run/proto-fleet-ha/patroni.yml \
  edit-config proto-fleet --set member_slots_ttl=12h --force
sudo docker exec -u postgres proto-fleet-ha-patroni-1 \
  patronictl -c /run/proto-fleet-ha/patroni.yml show-config
```

No restart is required. Increasing retention does not recover WAL that has
already been removed.

### PostgreSQL worker and connection capacity

| Setting | Limit |
| --- | --- |
| PostgreSQL workers | 19: eight Timescale, eight parallel-query, three spare |
| PostgreSQL connections | 1,200: two API pools plus 200 slots for other clients |
| Connections per HA API | 500 open, 500 idle |
| Database connection lifetime | 15 minutes |
| Miner-handle cache | 100,000 entries, one-minute expiry |

The HA connection settings do not apply to standalone profiles. Larger pools
and caches use more memory. Miner-handle invalidation rules are unchanged.

Patroni reads these PostgreSQL limits from its shared cluster configuration;
local `postgresql.parameters` values are ignored. New clusters use
`bootstrap.dcs.postgresql.parameters`.

Existing clusters need the database limits set before updating Fleet. An
application update does not change shared settings. Record the current values
and identify the primary and synchronous standby:

```bash
sudo docker exec -u postgres proto-fleet-ha-patroni-1 \
  patronictl -c /run/proto-fleet-ha/patroni.yml list
sudo docker exec -u postgres proto-fleet-ha-patroni-1 \
  patronictl -c /run/proto-fleet-ha/patroni.yml show-config
sudo docker exec -u postgres proto-fleet-ha-patroni-1 \
  psql -X -d postgres -c 'SHOW max_worker_processes; SHOW max_connections;'
```

Check both effective limits on both database hosts. If the worker limit is below
19 or the connection limit is below 1,200, schedule a database maintenance window.
Confirm healthy HA, synchronous replication, and no replication lag. Apply the
shared settings once. Omit any parameter already at or above its target so this
procedure only increases limits:

```bash
sudo docker exec -u postgres proto-fleet-ha-patroni-1 \
  patronictl -c /run/proto-fleet-ha/patroni.yml \
  edit-config proto-fleet --pg max_worker_processes=19 --pg max_connections=1200 --force
```

Restart the current standby with `patronictl restart proto-fleet <standby>
--pending --force`. Confirm that it uses the target limits and has returned to
synchronous streaming with no lag. Then restart the current primary with
`patronictl restart proto-fleet <primary> --pending --force`. Run these commands
through the same `docker exec` and Patroni configuration path shown above. Do not
restart both databases together. The primary restart can interrupt database access.
The `--force` option skips interactive prompts; complete the checks above first.

Verify the effective limits on both hosts, no pending restart, healthy
`fleet-ha status`, fresh telemetry, and successful scheduled jobs. Record the
change and observe the next busy maintenance interval for worker-start failures.
Changing these limits does not enable topology cleanup.

Before reducing the connection limit, restore smaller API pools on both hosts.
If a rollback decreases either database limit, restart the primary before the standby.
Follow [Patroni's shared-memory parameter procedure](https://patroni.readthedocs.io/en/latest/patroni_configuration.html#postgresql-parameters-that-touch-shared-memory)
for restart ordering. Restoring previous limits can restore worker or connection
pressure.

### HA readiness alerts

Each database host runs the same file-provisioned Grafana rule. The active
Fleet runtime evaluates the full `fleet-ha status` failover-readiness check
every 30 seconds and writes `fleet_ha_failover_ready` to the shared TimescaleDB
metric table. The first value of zero, or no fresh sample for two minutes,
creates the **HA Failover Readiness Degraded** alert for every active
organization. Its dedicated five-second notification group normally delivers
within 5–35 seconds of a failed sample without increasing status-probe load.

Grafana remains standalone on each host and listens only on
`127.0.0.1:3030`. Both instances use the same ordered two-host PostgreSQL
datasource, so either Patroni member can serve the replicated metric table.
Each Grafana posts its webhook to the local Fleet API; only the active Fleet
runtime accepts and delivers it. Configure an alert channel in Proto Fleet as
usual. No Datadog integration or separate HA monitoring service is required.

Only the file-provisioned HA readiness rule is identical on both hosts.
Grafana silences, UI-created rules, and other SQLite-backed Grafana state stay
local to one host and do not follow Fleet ownership during failover.

Alerting is deliberately best-effort and does not replace the operator status
contract. If the active host's local PostgreSQL is unavailable, Grafana falls
back to the peer PostgreSQL member. A complete PostgreSQL outage or loss of the
active host's Grafana or Fleet delivery path can still delay notification until
an evaluator and active Fleet delivery path are available on the same host. Use
`fleet-ha status` for the authoritative current reason codes.

## Update a passive Fleet host

HA disables application-triggered updates. On the passive database host, run:

```bash
sudo /opt/proto-fleet/deployment/ha/fleet-ha update v0.2.11
```

The local updater downloads the release from the fixed Proto Fleet GitHub
release origin, verifies its SHA256 checksum, builds and persists the staged
Fleet images, then rechecks that this host is passive. It stops and replaces
`fleet-api`, `fleet-client`, and the local Grafana sidecar; etcd, Patroni,
PostgreSQL, and keepalived remain running. The command returns only after the
target version is healthy and passive.

For orchestration that prepares both hosts before either application stops,
first require `prepared-update-v1` in **both** the installed CLI's
`fleet-ha update --capabilities` JSON and the running updater's
`/v1/status` `capabilities` list on each host. Run the following on both hosts,
including the active host, and require both preparations to succeed:

```bash
sudo /opt/proto-fleet/deployment/ha/fleet-ha update v0.2.11 --prepare-only
```

Preparation verifies and extracts the release, preserves configuration, loads
images, checks the target schema, and fsyncs a private prepared tree and receipt
while the old application stays online. It also checks that the target CLI
supports the protocol. The receipt survives updater restarts and binds the
release to its source version and configuration. Configuration changes, missing
images, a different target, or changed prepared files require preparation again.
Activation never silently downloads or prepares a missing release.

Activate the passive host with `fleet-ha update v0.2.11 --prepared`, then use
`fleet-ha update v0.2.11 --prepared --complete` on the old active host. Use
`--prepared` without `--complete` if the peer has already taken over. Activation rechecks
the schema, loaded image availability, local role, and configuration before the
existing stop/swap/recovery flow. It does not repeat extraction or image loading.

Install the first release introducing this protocol through the ordinary update
workflow. Only later rollouts can prepare both hosts this way; require both
capability probes rather than inferring support from a version number.

Controlled starts of a stopped passive application can skip the normal
15-second restart delay after confirming a healthy active peer. A root-owned,
one-shot token is consumed before Fleet executes and removed on failed starts.
Every later container process restart retains the cooldown; systemd startup
also clears leftover tokens.

After the peer is confirmed on the target release, complete the update from
the old active host:

```bash
sudo /opt/proto-fleet/deployment/ha/fleet-ha update v0.2.11 --complete
```

If the updated host has already become active, the old host is now passive.
Run the ordinary `fleet-ha update v0.2.11` command on that passive host instead.

The source release must already contain this HA update protocol. HA is being
introduced for new deployments, so an older experimental HA installation that
predates `update --complete` must be reinstalled at the supported baseline
rather than upgraded through this workflow.

An HA profile installed from a release without the bundled Grafana readiness
alert cannot adopt it through an application-only update: the fresh install
creates shared Grafana credentials and the read-only `grafana_ha_ro` database
role. Reinstall both database hosts at this baseline before using later rolling
updates.

The updater stages everything first, stops the local Fleet containers, and
waits for the updated peer to serve the VIP with the target version. Only then
does it swap and restart the local application as passive. If takeover does
not complete within 35 seconds, it restarts the old local release without
swapping. Qualification still requires a healthy takeover in less than 15
seconds. This is a bounded interruption, not a zero-downtime update.

If an update reports pending HA application recovery, retry recovery with
`sudo systemctl restart proto-fleet-updater.service`, then run
`sudo /opt/proto-fleet/deployment/ha/fleet-ha status /etc/proto-fleet/ha/node.env`.
If the target version is already installed and healthy, do not rerun the
update. Retry only if the old version remains: use the ordinary update while
passive, or `--complete` while active after the peer reaches the target.

## Uninstall or reinstall HA

Run the `fleet-ha` binary from the new extracted release, not the copy inside
the installation being removed. The command is local to one host and requires
an interactive root session:

```bash
sudo ./deployment/ha/fleet-ha uninstall --purge-data
```

Use `--purge-data` when preparing the host for a fresh guided installation. It
removes the HA configuration, credentials, PostgreSQL and etcd data, plus the
exact HA Grafana volume when the installed HA profile's ownership marker is
present, only after the local services have stopped successfully. Older HA
profiles without that marker leave any same-named Grafana volume untouched.
Without the flag, the command preserves
`/etc/proto-fleet/ha`, `/var/lib/proto-fleet/ha`, and Grafana's local state as
inert local state. That retained state blocks a fresh install and cannot be
purged by a later uninstall invocation.

The command preserves Docker, installed packages, images, unrelated Docker
volumes, unrelated nftables configuration, host networking, and SSH access.
For a complete three-host reset, run it on the witness, then the passive Fleet
host, then the active Fleet host. It does not connect to or modify the peer
hosts.

The uninstaller supports intact HA installations only. Missing or corrupt
installation ownership files still require manual recovery or reimaging.

## Qualification

The distributions above are installer-compatible targets. The HA profile is
supported only after the dedicated-host qualification records successful Debian,
Ubuntu, and 64-bit Raspberry Pi OS runs. Other derivatives remain unqualified
until exercised explicitly.

Run static profile checks in CI or locally:

```bash
./tests/test-profile.sh
```

After the cluster is healthy, run the real profile test from both database
hosts. Set `HA_PROFILE_MIGRATE=1` only for the first run:

```bash
PROTO_FLEET_HA_PROFILE_TEST=1 \
HA_PROFILE_MIGRATE=1 \
HA_PROFILE_FLEET_HOST=ha-a \
HA_PROFILE_ETCD_ENDPOINTS=https://10.40.0.11:2379,https://10.40.0.12:2379,https://10.40.0.13:2379 \
HA_PROFILE_ETCD_PASSWORD_FILE=/etc/proto-fleet/ha/fleet-etcd-password \
HA_PROFILE_SERVICE_CA=/etc/proto-fleet/ha/service-ca.crt \
HA_PROFILE_DEPLOYMENT_VERSION_FILE=/path/to/deployment/version.txt \
HA_PROFILE_DB_DSN="$DB_DSN" \
go test ./server/internal/ha -run '^TestProductionHAProfile$' -v
```

Repeat on `ha-b` without `HA_PROFILE_MIGRATE`. The emitted
`HA_PROFILE_EVIDENCE` line proves that the deployment artifacts, etcd leader,
Patroni primary, and connected PostgreSQL writer agree.
The qualification workflow owns the complete failure matrix and evidence.

The updater accepts newer stable releases and release candidates. It verifies
the release archive and runtime safety, but it does not decide whether a
skipped-version application-only update is compatible with the installed
database and DCS substrate. Check the target release notes and migration
requirements before updating. Database, DCS, and VIP services remain pinned
and are never restarted by this command.

A passive update rechecks the local role, active peer, and control path just
before stopping Fleet. This crash-only profile accepts the small role-change
window before process exit; if the peer fails in that interval, durable update
recovery restarts the local application.

A planned Fleet stop closes HTTP admission and drains requests before stopping
runtime jobs. After a clean drain and renewal shutdown, Fleet expires only its
exact live lease; the stored epoch remains and the peer can acquire immediately.
The drain includes pending background unpairs and confirmed plugin process exit.
Endpoint-probe suppression lasts only through the HTTP shutdown deadline. If a
handler remains blocked, Fleet stops lease renewal and takes the fatal-abort path;
voluntary release still requires completed cleanup.
Failed or incomplete cleanup, ownership loss, and crashes keep the normal
lease-expiry path. Active application updates stop the API first, retaining nginx while Fleet
attempts its clean drain. Docker forces an incomplete API stop after three
seconds. Compose then tears down the remaining application containers with a
one-second grace. Each of the two commands has its own five-second bound. The
update still verifies that the peer serves the public endpoint.

## etcd capacity

See [retention, capacity monitoring, existing-cluster adoption and supervised
recovery](etcd-maintenance.md). Application updates do not apply etcd settings.
