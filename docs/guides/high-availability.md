# High availability

This guide deploys maintenant on two nodes, on two sites, with a third machine that
settles disputes between them. One node runs the service, the other waits. When the
active node is lost, the other one shoots it, takes the service address and starts the
binary, with no human action. Orchestration is done by [OpenSVC om3](https://book.opensvc.com/);
the roles and templates are in
[`deploy/ha`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha).

!!! note "Edition"

    The guarantees of this guide need the **Pro** edition. The roles install the binary of
    the official release, the only one that can verify a Pro licence. Without a Pro licence
    the roles do not refuse: they warn, and report the edition the service runs. Below Pro, the
    cluster, the fencing and the failover of the address and of the service work the same,
    but the binary ignores `MAINTENANT_SQLITE_SYNCHRONOUS=FULL`,
    `MAINTENANT_REQUIRE_STATE_DIR` and `MAINTENANT_REQUIRE_EXISTING_DATA` and logs a warning
    naming them. In `sqlite/drbd` the journal then runs `NORMAL`, so a crash can lose writes
    already acknowledged, and in both replicated modes the service starts on a missing or
    empty data set instead of refusing. `--mode=server`, which the agents need, requires the
    Personal edition: in Community the product refuses to start in that mode, and the run
    stops on the start of the service with that message in the journal.

!!! note "What is measured and what is not"

    Every figure in this guide comes from a run of the test bench, and names the report it
    comes from. The bench is four virtual machines on one host, with fast networks and a
    fencing that destroys a virtual machine instantly. Your latencies and your fencing
    device will add to the figures. Sections that describe something the bench has not
    played say so.

## Overview

| Machine | Runs |
|---|---|
| Node A, node B | the om3 daemon; the service (the service address, the storage resources of the mode, the binary); a `maintenant-agent` that watches the node; the fencing callout; the cluster alert hooks |
| Arbitrator | the vote endpoint (`opensvc-arbitrator`, port 1216); an om3 relay (port 1215) that carries a third heartbeat; in `sqlite/drbd`, the diskless third DRBD vote |

The service address moves with the service. Agents and operators reach the instance
through a name that resolves to that address, never through a node.

The deployment never gives the service back on its own: after a failover it stays on the
node that took it until you ask for a giveback.

Nothing tied to one node lives inside the service. Each node is watched by an ordinary agent enrolled outside the service. The
API still lists one more host named `Local`: a live reading of whichever machine answers
at that moment. It is not stored and has no identity. The hosts to trust are the agents.

## Modes and what each one guarantees

Three modes are implemented and measured.

| Mode | What it protects | RPO | Service back after the loss of the active node |
|---|---|---|---|
| `ip-only` | the address and the process, not the data | not applicable: each node has its own data | median 24.4 s, worst 26.0 s |
| `postgres/streaming` | the data, in a PostgreSQL primary with a synchronous standby | 0 while the standby is synchronous | median 30.7 s, worst 32.2 s |
| `sqlite/drbd` | the data, in a SQLite file on a DRBD volume | 0 with `synchronous=FULL` | median 27.1 s, worst 29.0 s |

The recovery figures are scenario 2, the abrupt destruction of the active node, played 20
times, measured from outside every 100 ms on the service address. They include the
detection (om3 declares a peer lost 10 to 15 s after its last heartbeat), the fencing, the
promotion of the data and the start of the binary. Sources:

- `ip-only`: [`20261026-130924-ip-only`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261026-130924-ip-only), om3 rc53. It has not been replayed since rc62.
- `postgres/streaming`: [`20261112-104044-postgres-streaming`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261112-104044-postgres-streaming), om3 rc62, 28.3 to 32.2 s, 0 of 1 483 acknowledged writes lost.
- `sqlite/drbd`: [`20261114-104923-sqlite-drbd`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261114-104923-sqlite-drbd), om3 rc62, 24.1 to 29.0 s, 0 of 1 454 acknowledged writes lost.

A voluntary switchover (scenario 1, one run each) takes 7.2 s in `postgres/streaming` and
5.5 s in `sqlite/drbd` ([`20261118-002803-postgres-streaming`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261118-002803-postgres-streaming),
[`20261118-023845-sqlite-drbd`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261118-023845-sqlite-drbd)),
and 7.5 s in `ip-only` (rc53). Those two full runs played 25 scenarios each (22 and 20
passed, none failed, the others do not apply to the mode) with 0 acknowledged writes lost
out of 1 382 and 1 343. In the two 20-run reports above, the agents came back with the same
identity within 6 s of the service, and the failover caused no alert. The history the
collector did not record during the move is reported separately as a gap (31 to 38 s in
the scenario 2 runs of the four reports above and of the two full runs). It is missing history, not lost writes.

### `sqlite/drbd`: the reference mode without an external database

The state root, `/var/lib/maintenant`, is an ext4 file system on a DRBD 9 volume. The
passive node keeps its copy connected as secondary. A failover promotes the volume on the
survivor, mounts it, lets SQLite replay its journal and starts the binary.

The RPO is 0 when one node is lost, under these conditions, each enforced by the roles
unless noted:

- DRBD protocol C: a write completes only when it has reached both disks. The roles refuse to finish unless the running kernel reports `protocol C`, `disk-flushes yes`, `md-flushes yes`, `allow-two-primaries no`, `after-sb-0pri`, `after-sb-1pri` and `after-sb-2pri` set to `disconnect`, `quorum majority` and `on-no-quorum suspend-io`.
- `MAINTENANT_SQLITE_SYNCHRONOUS=FULL`. The roles refuse `sqlite/drbd` below it. At `NORMAL`, SQLite acknowledges a commit before its write-ahead log reaches the disk, so DRBD never sees it when the node dies. Played 20 times with `NORMAL`, scenario 2 lost 3 to 7 acknowledged writes each time (a window of 0.3 to 0.7 s, om3 rc30, 2026-10-18, described in [the README](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/README.md#the-loss-window-of-synchronousnormal-in-sqlitedrbd)). The same scenario at `FULL` loses nothing.
- Three DRBD votes: the two nodes and a diskless vote on the arbitrator. A node cut from both others freezes its writes instead of diverging.
- The file system is mounted with barriers (`barrier=1`).
- Fencing, so that the survivor never starts while the other node can still write.
- Disks and controllers that honour flushes. The bench disks are virtual, so the bench cannot show this about your hardware.

With one copy absent, the active node keeps its quorum (itself and the arbitrator) and
acknowledges writes that exist on one disk only, until the other copy is back and
resynchronised (scenario 21 plays the return and loses nothing). If the active node fails
in that window, the stale copy is `Outdated`, and the cluster neither fences from it nor
starts the service on it: you get an outage until the other copy returns, not a silent
loss. The bench plays that refusal during a partition (scenarios 5 and 24). It has no
scenario for the double failure itself.

### `postgres/streaming`: PostgreSQL primary and synchronous standby

PostgreSQL 16 runs on both nodes, outside the service. The service carries the primary
role: starting it promotes the local standby. OpenSVC has no PostgreSQL driver, so the
promotion, the guard that stops a returning node from starting as a primary, and the
rebuild of the former primary as a standby are scripts of this project (`maintenant-pg-*`,
installed by the `postgres_ha` role).

The RPO is 0 under these conditions:

- `synchronous_commit = on` with `synchronous_standby_names` naming the peer: a commit is acknowledged once the standby has flushed the WAL. `fsync` and `full_page_writes` are on.
- The standby is promoted only after fencing, only if it has caught up with a primary since it was built, and only if no other node answers as a primary.
- **Standby absent while the primary keeps running** (scenario 15). `postgres_ha_standby_missing: block`, the default, makes writes wait and refuses them while the standby is gone, so nothing acknowledged can be lost. Played in [`20261118-002803-postgres-streaming`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261118-002803-postgres-streaming): 0 lost. `continue` drops the primary to asynchronous replication after `postgres_ha_standby_missing_grace_seconds` (10 s). Writes acknowledged from then on are exposed until the standby is back, so the RPO is above 0 for that window. `continue` has not been played on the bench.
- **A promotion opens a loss window.** Before promoting, the survivor drops to asynchronous replication, whatever `postgres_ha_standby_missing` says, so that no commit waits for the destroyed peer. Until the former primary has been rebuilt as a standby and less than one WAL segment behind (the journal line `event=sync_restored`), the new primary has no synchronous copy, and a second failure in that window can lose writes acknowledged since the promotion. The rebuild by `pg_rewind` took 7.4 s at worst over 53 returns ([`20261027-102309-postgres-streaming`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261027-102309-postgres-streaming), rc53).
- The primary keeps at most `max_slot_wal_keep_size` (2 GB) of WAL for an absent standby. Past it the standby is rebuilt from a full copy (scenario 17), and the primary never fills its disk waiting.

### `ip-only`

The service address and the binary move; the data does not. Each node starts its own data
set, and the second one starts empty on its first failover. Use it to try the cluster, or
for an instance whose state you can lose. It is not a data protection mode.

### `postgres/drbd`

PostgreSQL as a single instance on the DRBD volume is planned and not played yet. There is
no service template for it, so `ha_mode=postgres/drbd` is refused, and this guide has no
figure for it.

### Modes that are not supported

| Mode | Verdict | Reason |
|---|---|---|
| **SQLite on NFS or SMB** | **Not supported**, even with a single mounter | maintenant opens SQLite in WAL mode with several connections, and SQLite's own documentation says WAL does not work over a network file system. The workarounds (`locking_mode=EXCLUSIVE`, `nolock`) either need an application change to a single connection or remove the protection. One mounter does not remove concurrency at failover: the locks of the dead node last until the lease and grace period end (90 s plus 90 s for NFSv4). Durability depends on caches on the client and the server that the application cannot see, and an NFS export in `async` mode breaks the protocol. |
| LiteFS | Excluded | asynchronous replication (its own documentation says a short window of data loss remains if the primary dies), a FUSE mount, a leader lease that is either held in Consul or static, in which case there is no automatic failover, and a project that was still pre-1.0 with no release or commit since 2025-04-22 when this was checked in August 2026. |
| rqlite, dqlite, cr-sqlite, Marmot, mvSQLite, Turso | Excluded | each changes the driver, the engine or the architecture of the product, and most need three nodes. |
| MD RAID1 over iSCSI or NBD | Not retained | no detection of a split brain. |
| ZFS or btrfs send/receive | Not retained | asynchronous: the RPO is the period between two sends. |

### Complements for recovery off site

These are not high availability. They protect against the loss of both nodes.

| Tool | RPO | Note |
|---|---|---|
| Litestream | about 1 s | replicates the SQLite WAL to object storage or a file target; its own documentation calls it primarily meant for disaster recovery |
| `sqlite3_rsync` | the period between two runs | consistent one-way snapshot over ssh; experimental since SQLite 3.47.0 |

Neither is installed by the roles.

## Prerequisites

### Machines and network

- **Three machines on Debian 12 (bookworm).** om3 publishes `opensvc-server` for bookworm on its production channel, and as of 2026-10-26 only `opensvc-client` for Debian 13, which cannot host a cluster node.
- **Two sites for the nodes, a third place for the arbitrator.** The third machine must not share a failure with either node (power, switch, provider zone). The bench gives the nodes 2 vCPU and 4 GiB and the arbitrator 1 vCPU and 1 GiB. With `sqlite/drbd`, the arbitrator builds the DRBD module too, and `dkms` was killed at 512 MiB.
- **A dedicated disk on each node** for the replicated state: `ha_drbd_backing_device` in `sqlite/drbd` (its content is never kept, and the role refuses a disk that carries a signature and no DRBD metadata), `ha_postgres_data_device` in `postgres/streaming` (formatted as ext4 if it has no signature, mounted on `/var/lib/postgresql`).
- **One layer-2 network for the service address and the nodes.** The service template declares the address on the interface that holds the node's `ansible_host`, so the service address must belong to that network. A provider floating IP that moves through an API is not handled by these roles. The heartbeats, DRBD (port 7789) and PostgreSQL replication (port 5432) use the `ansible_host` addresses.
- **Ports.** Service HTTP (`ha_service_http_port`, 8080) and gRPC (8443, `server` mode) on the service address. om3 listener 1215 on every machine. The arbitrator answers on 1216 and the relay on 1215. DRBD 7789 and PostgreSQL 5432 between the nodes, and from the arbitrator to the nodes (the PostgreSQL vote reads both nodes). The direct heartbeat uses om3's defaults.
- **The hostname of each machine equals its inventory name.** The roles write `/etc/hosts` and the DRBD configuration from the hostname, and the arbitrator recognises a node by the address it reaches the vote endpoint from. With another hostname, the node's vote is always granted.
- **A DNS name for the service** (`ha_service_name`) that resolves to the service address. The agents are handed that name. A name that resolves to a node would send them back to the node that just died, and the roles refuse a gRPC URL that names a node. Without DNS, set `maintenant_agent_resolve_service: true` to have the roles write the name in `/etc/hosts` on the nodes.

### Fencing

Fencing is mandatory. Before a survivor starts a service its peer was running, it shoots
that peer. A deployment with no fencing is refused, not warned about.

You provide two shell commands in `inventories/prod/group_vars/all.yml`:

```yaml
ha_fencing_method: ipmi
ha_fencing_command: 'ipmitool -H "$ha_fencing_target-bmc" -I lanplus -U fence -f /etc/opensvc/fencing_ipmi.pass chassis power off'
ha_fencing_check_command: 'ipmitool -H "$ha_fencing_target-bmc" -I lanplus -U fence -f /etc/opensvc/fencing_ipmi.pass chassis power status'
```

- The callout sets `ha_fencing_target` to the node to shoot and runs your command with `/bin/sh -c`, as root, on the survivor. It is a shell variable: the target is only known when the fence runs.
- The command must exit 0 only when the peer is confirmed down. The check command must prove the mechanism answers without shooting anything. The roles run it from each node against its peer at deploy time (`maintenant-fence --check <peer>`), so that the cluster does not discover during an incident that it cannot fence.
- The roles install no credentials. In the example, `fence` is the BMC account and `ipmitool -f` reads its password from `/etc/opensvc/fencing_ipmi.pass`: create that file on both nodes, owned by root, mode `0600`, before running the roles. The fencing check fails the deployment while it is missing. Use whatever your hardware offers: IPMI, a PDU, or the provider's API (`ha_fencing_method` is a label).
- A fence that cannot prove the peer went down exits non-zero. om3 then starts the service anyway, so the callout leaves `/var/lib/maintenant-fence/failed-<node>` behind, and `maintenant-fence --guard`, which runs before the service address comes up, refuses the start while that file exists. A later successful fence of the same node removes it. Otherwise make sure the node is down, remove the file, and start the service.
- A node whose DRBD copy is `Outdated` neither fences nor starts, and leaves no mark: the peer that outdated it is alive and holds the data.

**Power off or power cycle.** The bench fences by power off, and every figure in this guide
was taken that way. A power cycle brings the fenced node back by itself, which then
resyncs from the survivor. It must still be a power off first: `ipmitool chassis power cycle`
returns as soon as the BMC accepts the request and proves nothing. Write the steps out:

```yaml
ha_fencing_command: >-
  ipmi() { ipmitool -H "$ha_fencing_target-bmc" -I lanplus -U fence -f /etc/opensvc/fencing_ipmi.pass "$@"; };
  ipmi chassis power off || exit 1;
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    ipmi chassis power status | grep -q 'is off' && { ipmi chassis power on || :; exit 0; };
    sleep 1;
  done;
  exit 1
```

The return of a power-cycled node has not been played on the bench. During a partition
between the sites with the relay down, the rebooted node can come back still cut from its
peer. In `sqlite/drbd` the `Outdated` refusal stops the loop. In `postgres/streaming` the
selective vote does, but that return was not played. In `ip-only` nothing does yet, so
keep power off there. See [the README](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/README.md#power-off-or-power-cycle).

### Clocks

The agents tolerate 300 s of clock drift, and a failover moves the server to another
clock. The roles install and enable `systemd-timesyncd` on the nodes (they do not look for
another time daemon first), compare the clocks of the two nodes, and refuse to continue
when they differ by more than 30 s. The arbitrator's clock is not compared.

### TLS pair (`server` mode)

In `server` mode, agents verify the service's certificate, and the service is the same
whichever node carries it, so both nodes hold one pair. The roles generate a self-signed
pair on the control machine (RSA 4096, 825 days, `CN` and subject alternative names set to
the service name and address) in `<build directory>/tls/server.crt` and `server.key`,
install it on both nodes in `/etc/maintenant/tls`, and hand the same certificate to the
agents. They generate it only when `server.crt` does not exist, so you can place a pair of
your own there before the first run. Plan its renewal before the 825 days are over: the
renewal procedure has not been played.

### Kernel and DRBD (`sqlite/drbd`)

The Debian kernel carries DRBD 8.4. DRBD 9 is a module built out of tree by `dkms`, from
LINBIT's public `proxmox-8` suite (built on bookworm), pinned to `drbd-dkms 9.2.20-1` and
`drbd-utils 9.35.0-1`. The roles install the headers of the running kernel and the headers
metapackage of its flavour, so that a later kernel update brings its headers and `dkms`
builds the module for it (see [Updating the kernel](#updating-the-kernel)). Nested
virtualisation is needed by the bench only.

### The frozen OpenSVC release

The only place a version is chosen is `deploy/ha/ansible/group_vars/all/versions.yml`.
It pins om3 `v3.0.0-rc62` from OpenSVC's production channel (`opensvc-server
3.0.0~rc62.0.ge29c763a7+deb12`), PostgreSQL 16.15 from the PGDG repository, and DRBD 9.2.20.
The `opensvc` role holds the package with an apt pin and refuses to go on if `om --version`
is not the pinned release, because every measurement is attached to a release. om3 has no
GA release: the pin is a release candidate. The OpenSVC repository does not keep old
candidates (it dropped everything older than rc55 on 2026-11-11), so keep a copy of the
package you run.

### The control machine

The roles run from a machine that is none of the three:

- a checkout of the repository, for the roles and the inventory;
- HTTPS access to `github.com` and `api.github.com`: the roles download the binary of the release from GitHub;
- [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 3 or later, which verifies that the checksums of the release were signed by its release workflow. Without it the run stops; `-e maintenant_release_skip_cosign=true` skips that signature check and keeps the checksum check of the binary;
- `ansible-core` and `openssl`, and the collections of `deploy/ha/ansible/requirements.yml` (the production run uses `ansible.posix`; `community.libvirt` is the bench's);
- SSH access to the three machines with a user that can `sudo`;
- HTTP access to the service address, because the roles check the health and the edition of the running service and create the agents' enrollment tokens through its API;
- `MAINTENANT_LICENSE_KEY` (your Pro key) in the environment. Without it the roles warn and go on (see the Edition note above).

The roles keep what they download and generate in `~/.cache/maintenant-lab/maintenant-build`
(`maintenant_build_dir`): the binary of the release and its signed checksums, the TLS pair, the
generated PostgreSQL and relay passwords, the telemetry identity. Re-running the playbook reuses what is there, so back
that directory up and keep it where you run the roles.

## Installation

### Fill in the inventory

Edit `deploy/ha/ansible/inventories/prod/hosts.yml`:

| Variable | Meaning |
|---|---|
| `ha_service_address` | the address the service carries |
| `ha_service_http_port` | the port of the web interface and the API (8080) |
| `ha_service_name` | the DNS name the agents and operators use |
| `ansible_host` of each host | its address on the network that carries the heartbeats, the replication and the service address |
| `ha_preferred: true` on one node | the node that seeds the first DRBD synchronisation or builds the first PostgreSQL primary, and the one `om cluster enroll` is run from. The service's order of preference follows the order of the hosts under `opensvc_cluster`, so list it first |

Set `ansible_user` to an account that can `sudo` on the three machines. Keep
`maintenant_mode: server`: the agents connect to the service over gRPC.

`ha_site` and `ha_interconnect_network` are informational: no role reads them.

In `inventories/prod/group_vars/all.yml` set the three fencing variables (see
[Fencing](#fencing)), `ha_drbd_backing_device` or `ha_postgres_data_device` for your mode,
and `ha_alert_webhook` if you want the cluster alerts delivered somewhere other than the
journal.

### Run the roles

```sh
cd deploy/ha/ansible
export MAINTENANT_LICENSE_KEY=...
ansible-galaxy collection install -r requirements.yml
ansible-playbook -i inventories/prod/hosts.yml site-prod.yml -e ha_mode=sqlite/drbd
```

`ha_mode` is `ip-only` (the default when you omit it), `postgres/streaming` or
`sqlite/drbd`. The playbook installs the latest release of maintenant: it reads the release
from GitHub, verifies the cosign signature of its `SHA256SUMS`, downloads the binary for the
architecture of the nodes (`amd64` or `arm64`, the same on both) and checks its sha256 against
that file. To stay on a release, set `maintenant_release_tag` (for example `v1.11.0`) in
`inventories/prod/group_vars/all.yml`. The playbook then plays, in this order: the arbitrator endpoint and the relay;
om3 and the cluster (enrollment of the second node with `om cluster enroll`), quorum, the
fencing callout and the cluster alerts; DRBD on the nodes and the arbitrator
(`sqlite/drbd`); the product, its application test, PostgreSQL (`postgres/streaming`) and
the OpenSVC service; the agent on each node. It can be run again: a second run changes
nothing that is already right.

### What the run refuses

The run stops, with a message naming the cause, when:

- no fencing method, command or check command is set, or the check fails from a node against its peer;
- a node is not Debian 12, or om3 is not the pinned release;
- the nodes do not see each other as one cluster, quorum is not on, the arbitrator is not `up` from a node, the split action is not `reboot`, or the relay heartbeat does not beat;
- the interval of the relay heartbeat would exceed the heartbeat timeout;
- (`sqlite/drbd`) there are not exactly two nodes, no backing device is set, the disk holds another signature and no DRBD metadata, the loaded module is not DRBD 9, a safety setting listed above is not what the kernel runs, a node does not count three votes, or DRBD would notice a cut after om3 asks the arbitrator for its vote (`ping-int` plus `ping-timeout` must stay below the heartbeat timeout minus its interval);
- (`postgres/streaming`) there are not exactly two nodes, the standby would notice a lost primary after om3 asks (`wal_receiver_timeout` below the same limit), or the cluster could not be rewound (`pg_rewind` needs `wal_log_hints` or data checksums, and `full_page_writes`) or has no bounded WAL retention for the standby;
- the nodes do not all run the same architecture, cosign 3 is missing from the control machine, the signature of `SHA256SUMS` does not verify, or the binary does not match its checksum;
- `maintenant_mode` is neither `embedded` nor `server`, the state root guard is off, the settings turn on the embedded agent or set `MAINTENANT_RUNTIME`, the product account is in the `docker` group, the gRPC URL names a node, or the clocks differ by more than 30 s;
- no interface of a node holds its `ansible_host`;
- the service does not come up on exactly one node within three minutes (the message carries the last lines of the binary's journal);
- an agent does not appear as an available host within a minute.

A missing licence is not refused: the run warns before installing the binary and, at the end, prints the
edition the service runs, with a warning when it is not `pro`.

### The data set must exist

The binary refuses to start without an explicit state root: the roles set
`MAINTENANT_STATE_DIR` and `MAINTENANT_REQUIRE_STATE_DIR=1`. The first start has to create
the data set, so the roles start the service with `MAINTENANT_REQUIRE_EXISTING_DATA` off,
then turn it on in the service once it is up (in `sqlite/drbd` and `postgres/streaming`).
From then on, an unmounted volume, an empty volume or an empty database stops the start
with a message naming the setting, instead of creating an empty data set that the agents
would loop on. The bench plays both refusals (scenario 27).

### Check the result

From a node, as root:

```sh
om maintenant status            # the service: up on one node, stopped or standby on the other
om mon                          # the cluster: nodes, heartbeats, arbitrator
om daemon hb list -o json       # the relay heartbeat (hb#2) must be beating
```

From anywhere that reaches the service address:

```sh
curl -s http://<service address>:8080/api/v1/health | jq .
curl -s http://<service address>:8080/api/v1/license/status | jq .edition
```

`storage.connected` must be `true` and the edition `"pro"`. Then, per mode:

- `sqlite/drbd`, on each node: `sudo drbdadm status maintenant`. The disk of each node is `UpToDate`, every connection is `Connected`, and one node is `Primary`.
- `postgres/streaming`, on each node: `sudo /usr/local/sbin/maintenant-pg-state`. One node reports `"role": "primary"` with `standby.state` `streaming` and `sync_state` `sync`, the other `"role": "standby"` with `"receiver": "streaming"`.

A healthy cluster has exactly one node holding the service address, `om mon` showing both
nodes and every heartbeat beating, the arbitrator `up`, no instance frozen or stopped on
purpose, and the replication in the state above. Rehearse one failover before you rely on
it: `om maintenant switch` (see below) and, in a test window, a real power loss of the
active node.

## Operations

All `om` commands run as root on a cluster node.

### Voluntary switchover

```sh
om maintenant switch
```

The service stops on the active node in reverse order (the binary closes its journal, the
file system is unmounted, the volume demoted or PostgreSQL stopped) and starts on the
other. It took 5.5 to 7.2 s in the full runs above. Do this before rebooting or
servicing the active node, so that the move is a controlled one of a few seconds and not a failover of 25 to 30 s.

A node that goes away on purpose raises `node_stale` and `heartbeat_stale` alerts on the
other node, and `node_alive` and `heartbeat_alive` when it is back. That is expected.

### Return to normal

The service does not go back to the preferred node by itself. After a failover, wait until
the returned node is a current copy, then ask for it.

- `sqlite/drbd`: on the node to give back to, `drbdsetup status --json maintenant` shows its role `Secondary`, its disk `UpToDate`, a connection `Connected` to the holder whose `peer-disk-state` is `UpToDate`, and `out-of-sync` at 0.
- `postgres/streaming`: on the node to give back to, `sudo /usr/local/sbin/maintenant-pg-state` shows `"role": "standby"`, `"synced": true`, `"receiver": "streaming"`, and not fenced; on the holder, the same command shows `standby.state` `streaming`, `sync_state` `sync` and `lag_bytes` 0.

Then, on the node that holds the service:

```sh
om maintenant giveback
```

The bench refuses a giveback in any other state, and so should you: the copy of the
preferred node is the one that would take the writes. Giveback was played with the copy
cut off, refused, repaired, then accepted (scenario 19, 5.4 s and 5.7 s).

### Adding and evicting a node

The roles support exactly two cluster nodes in the data modes, so this section is about
replacing a machine. Neither procedure is replayed on the bench: the bench never removes a
node, and repairs a failed one in place.

To remove a node, drain it, then evict it from a node that stays:

```sh
om node drain --node <node> --wait
om cluster evict --node <node> --wait
```

The evicted node restarts as a single-node cluster with a secret of its own.

To enroll a node, the way the roles do it (the procedure of the om3 book for rc47 and
later): the joining node creates a token, and a node of the cluster enrolls it. The token
goes through `OSVC_JOIN_TOKEN`, never on a command line. Nodes are named, not addressed,
and `/etc/hosts` on every node has to map each node name to its interconnect address.

```sh
# on the joining node
om daemon auth --role join --duration 10m

# on a node of the cluster
read -rs OSVC_JOIN_TOKEN && export OSVC_JOIN_TOKEN
sudo --preserve-env=OSVC_JOIN_TOKEN om cluster enroll --node <joining node> --timeout 5m --wait
```

To replace a machine, evict the old one, install the new one under the same inventory name,
and run `site-prod.yml` again: the roles enroll it and rebuild its copy of the data from the
survivor (`sqlite/drbd` resynchronises the new disk, `postgres/streaming` builds a standby).

### Cluster alerts

The cluster can lose its arbitrator or one of its heartbeats while the service keeps
running, and nothing then fails until a second fault turns the loss into an outage. Each
node alerts on its own, with nothing but `sh`, `jq` and `curl`, whether the service runs
or not. Maintenant does not watch its own cluster: an alert that has to go through the
service would be lost in the failures it is about.

| Alert | Sent when |
|---|---|
| `arbitrator_down` | om3 on this node reports the arbitrator `down` |
| `arbitrator_up` | it reports it `up` again |
| `heartbeat_stale` | a receive stream (`hb#N.rx`) no longer beats for a peer |
| `heartbeat_alive` | it beats again |
| `node_stale` | no receive stream beats for a peer any more |
| `node_alive` | one beats again |
| `split_action` | this node lost the vote and is about to reboot itself |

Each alert is a line in the journal under the tag `maintenant-cluster`, and a JSON POST to
`ha_alert_webhook` when you set it:

```json
{"event":"heartbeat_stale","cluster":"maintenant","node":"site-a","at":"2026-11-14T10:00:00Z","peer":"site-b","hb":"hb#2.rx","text":"site-a: heartbeat hb#2.rx with site-b is stale"}
```

`event`, `cluster`, `node`, `at` (UTC, the node's clock) and `text` are always there. The
same alert comes from every node that sees it: a lost arbitrator is reported twice. Any
HTTP endpoint that accepts a JSON POST can take them. The POST has a 5 s timeout, is never
retried, and a failure leaves `event=webhook_failed` in the journal, which stays the record.
The webhook URL is in `/etc/default/maintenant-cluster-alert`. The mechanics are in
[the README](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/README.md#cluster-alerts).

### Diagnosis

Where to look:

| What | Where |
|---|---|
| The cluster and the service | `om mon`, `om maintenant status`, `om cluster status -o json` |
| The service's start, stop and application test | `journalctl -t maintenant-svc` |
| The binary's own output | `journalctl -t maintenant` |
| Fencing | `journalctl -t maintenant-fence`, and `/var/lib/maintenant-fence/` |
| Cluster alerts | `journalctl -t maintenant-cluster` |
| PostgreSQL promotion and rebuild | `journalctl -t maintenant-pg`, `/var/lib/maintenant-pg/events.log`, `maintenant-pg-state` |
| DRBD | `drbdadm status maintenant`, `drbdsetup status --json --statistics maintenant`, `journalctl -k` |
| The arbitrator's decisions (one line per vote) | `journalctl -u opensvc-arbitrator` on the arbitrator |

What the states mean:

- **`start failed` on an instance.** om3 never retries a failed start on its own. Read why in the journal, fix it, then `om maintenant instance clear`.
- **The service does not start on the survivor and `journalctl -t maintenant-fence` shows `event=fence_failed`.** The fence did not prove the peer is down, and the guard keeps the service stopped. Make sure the node is really off (power it off by hand if needed), remove `/var/lib/maintenant-fence/failed-<node>`, and start the service.
- **A DRBD copy is `Outdated` and its node refuses to fence or start.** This is the protection working: the peer still holds the quorum and the data. Bring the peer back, or wait for the resynchronisation. Nothing to override.
- **A volume refuses to promote** or `drbdadm primary` says `Need access to UpToDate data`. Read `drbdsetup status --json maintenant` on both nodes: an `Inconsistent` copy is resynchronising and waits; an `Outdated` copy is behind its peer; a connection in `StandAlone` is a split brain (see below); a node reporting `quorum: false` is cut from both others and its writes are suspended.
- **`promotion_refused` in `journalctl -t maintenant-pg`.** The script names the reason: the standby has not caught up since it was built (`never_synced`), the peer still streams or answers as a primary (`peer_streaming`, `peer_primary`), the node was overtaken and waits to be rebuilt (`fenced`), or a primary data directory has no proof that its peer is a standby after a reboot (`unproven`, where the message says to check which copy is newer and then create `/run/maintenant-pg/primary-allowed` on the node to keep). An overtaken node rebuilds itself as a standby with no action from you (`pg_rewind`, then a full copy if that fails).
- **The binary exits at start and names `MAINTENANT_REQUIRE_STATE_DIR` or `MAINTENANT_REQUIRE_EXISTING_DATA`.** The state root is missing, or the volume or database it should find is empty or not mounted. Do not turn the setting off: find the volume.
- **Storage that stops answering while the process lives.** `/api/v1/health` keeps answering 200 and reports the outage in `storage.connected`, and the application test treats `false` as degraded, which does not move the service by itself. The storage resource is what acts. In `postgres/streaming`, a PostgreSQL that stops answering is restarted in place by om3, and the service moves to the standby only if that restart fails (13 s of interrupted writes, 0 of 130 lost, no failover: [`20261115-212826-postgres-streaming`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261115-212826-postgres-streaming)). In `sqlite/drbd`, a frozen volume (`fsfreeze`, a snapshot for instance) blocks the writes, and neither the binary nor om3 notices; everything resumes when it thaws (72 s blocked, 0 of 71 lost, no failover: [`20261114-140242-sqlite-drbd`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261114-140242-sqlite-drbd)). A failing backing disk is detached and served by the peer instead.

### Resolving a storage split brain (`sqlite/drbd`)

A split brain happens when both nodes wrote to the replicated volume while they could not
see each other, usually after a double failure. DRBD detects it on reconnection, drops the
connection (`StandAlone`) and keeps both copies intact, and om3 refuses to promote the
volume. Nothing resolves it automatically: resolving means discarding the writes of one
side, and only you decide which.

**1. Recognise it.** On each node:

```sh
drbdadm status maintenant
journalctl -k | grep -i 'split-brain'
```

A connection to the other node in `StandAlone`, and `Split-Brain detected` in the kernel
log, confirm it.

**2. Freeze the service,** so that om3 does not try to start or move it while you work:

```sh
om maintenant freeze
```

**3. Choose the side to keep.** Read `drbdsetup status --json --statistics maintenant` on
both nodes and apply these rules in order:

| Rule | Why |
|---|---|
| Both nodes must report their volume. If one is silent, name no side. | the silent node may hold the newer writes |
| The only `Primary` | the service runs there: its writes are the ones clients saw last |
| The only disk `UpToDate` | the other copy is already known to be stale |
| The larger `out-of-sync` toward the peer | that side wrote more since the split |
| Otherwise, a tie | compare the data before choosing |

When no side is named, look at the data: the most recent rows of the SQLite database on
each side tell which one served the clients last.

**4. Optionally keep a copy of the side you discard.** On the node to discard, with
`<backing>` the disk DRBD sits on (`ha_drbd_backing_device`):

```sh
drbdadm down maintenant
dd if=<backing> of=/root/maintenant-discarded.img bs=4M conv=fsync
drbdadm up maintenant
```

**5. Discard one side.** On the node to discard, stop the instance if it runs there
(`om maintenant instance stop`), then:

```sh
drbdadm secondary maintenant
drbdadm disconnect maintenant
drbdadm connect --discard-my-data maintenant
```

On the node to keep, only if its connection is still `StandAlone`:

```sh
drbdadm connect maintenant
```

On the arbitrator too: it also saw the split and left its connection to the discarded
node `StandAlone`, and that node never counts its quorum vote again until it reconnects:

```sh
drbdadm adjust maintenant
```

DRBD resynchronises the discarded node from the kept one. Wait until both disks are
`UpToDate` and the connection is `Connected`:

```sh
drbdadm status maintenant
```

**6. Unfreeze:**

```sh
om maintenant unfreeze
```

The bench plays this procedure end to end (scenario 22, [`20261118-023845-sqlite-drbd`](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports/20261118-023845-sqlite-drbd)):
the discarded side loses the writes it took during the split, the kept database does not
hold them, and no acknowledged write of the kept side is lost. The same text is in
[`split-brain.md`](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/split-brain.md).

### Support data

Every cluster node carries `sos`, and journald writes to disk every second, so that a
fenced node keeps its last logs. The report OpenSVC support asks for is:

```sh
sudo sos report --enable-plugins opensvc --all-logs
```

Its OpenSVC plugin copies `/var/lib/opensvc/sec`, the private key of the cluster
certificate authority included. Look at what an archive holds before it leaves your
machine.

## Backup and restore

Replication protects against the loss of a node, not against the loss of both, nor against a
mistake that both copies faithfully replicate. A backup does. This section says what to back up
in each mode, how to take a consistent copy while the service runs, and how to bring the same
deployment back on new machines.

### What a backup must hold

Most of what the roles install is rebuilt from the inventory: the cluster, the arbitrator and the
relay, the service, `/etc/maintenant.env`, the scripts. Some of it is generated once, at random,
and would come back different. The table says which pieces have to come from the backup.

| Piece | Where it lives | On a new deployment |
|---|---|---|
| The database: monitors, heartbeats and their ping tokens, channels, triggers, alert history, the agent records | `sqlite/drbd`: `/var/lib/maintenant/maintenant.db` on the node that runs the service. `postgres/streaming`: the `maintenant` database on the primary | **From the backup.** |
| The telemetry identity (`instance_id` and its key pair) | `/var/lib/maintenant/shm/shm_identity.json` on the node that runs the service. In `postgres/streaming`, also kept on the control machine under `<build dir>/telemetry/` | **From the backup.** A new one would make the deployment report as another instance. |
| The gRPC certificate and key the agents connect to | `<build dir>/tls/server.crt` and `server.key` on the control machine, copied to `/etc/maintenant/tls` on the nodes | **From the backup** if anything outside the roles trusts that certificate. The roles hand the certificate to the agents they deploy, so those accept a new one. |
| Each agent's identity | `/var/lib/maintenant-agent/identity.json` on each monitored machine | **From the backup** when that machine is rebuilt too. Otherwise it is still on the machine. |
| The licence key | `MAINTENANT_LICENSE_KEY` on the control machine | Yours to keep, with your other secrets. |
| The inventory and its variables | your copy of `deploy/ha/ansible/inventories/` | Yours to keep, in version control. |
| The relay password, the PostgreSQL replication and arbitrator passwords | `<build dir>/opensvc/` and `<build dir>/postgres/` | Regenerated by the roles, and only used inside the cluster: no need to back them up. |
| The licence cache | `/var/lib/maintenant/.maintenant-license` | Rewritten by the product at each licence check: no need to back it up. |
| `/etc/maintenant.env`, the OpenSVC service, the scripts | the nodes | Rendered again by the roles, identical for the same inventory. |

`<build dir>` is `~/.cache/maintenant-lab/maintenant-build` on the control machine unless the
inventory sets `maintenant_build_dir`.

### Taking a backup

Run the commands on the node that runs the service (`om mon` shows it), as root. The service keeps
running.

**`sqlite/drbd`.** Copy the database with `VACUUM INTO`, which reads a consistent snapshot while
the product keeps writing (a plain `cp` of a database in write-ahead log mode is not consistent).
The nodes have no `sqlite3` command, so use the `sqlite3` module of Python:

```sh
install -d -m 0700 /root/maintenant-backup
runuser -u maintenant -- python3 -c 'import sqlite3, sys; sqlite3.connect(sys.argv[1]).execute("VACUUM INTO ?", (sys.argv[2],))' \
  /var/lib/maintenant/maintenant.db /var/lib/maintenant/tmp/backup.db
mv /var/lib/maintenant/tmp/backup.db /root/maintenant-backup/maintenant.db
python3 -c 'import sqlite3, sys; print(sqlite3.connect(sys.argv[1]).execute("PRAGMA integrity_check").fetchone()[0])' \
  /root/maintenant-backup/maintenant.db
cp /var/lib/maintenant/shm/shm_identity.json /root/maintenant-backup/
```

The integrity check must print `ok`. The copy is written under the state root first because the
product account can write there; it is moved out at once.

**`postgres/streaming`.** Dump the database on the primary:

```sh
install -d -m 0700 /root/maintenant-backup
runuser -u postgres -- pg_dump -Fc -d maintenant -f /tmp/maintenant.dump
mv /tmp/maintenant.dump /root/maintenant-backup/
cp /var/lib/maintenant/shm/shm_identity.json /root/maintenant-backup/
```

**In both modes**, keep with it, from the control machine, the certificate and the telemetry
identity the roles generated:

```sh
tar -C ~/.cache/maintenant-lab/maintenant-build -czf maintenant-controller.tgz tls telemetry
```

and, from each monitored machine whose agent should keep its identity if that machine is
rebuilt, `/var/lib/maintenant-agent/identity.json`. These files hold private keys: store the
backup accordingly.

Copy `/root/maintenant-backup` off the cluster. A backup that stays on the cluster disappears
with it.

### Restoring on new machines

The roles always start a new deployment on an empty data set: the first start creates it, then
the role turns on `MAINTENANT_REQUIRE_EXISTING_DATA=1` so that no later start accepts an empty or
missing one. The restore therefore comes after that first deployment, and replaces its data set
while the service is frozen. The setting stays on: the restored data set is not empty.

1. **On the control machine**, put the certificate and the telemetry identity back before
   anything is deployed:

   ```sh
   mkdir -p ~/.cache/maintenant-lab/maintenant-build
   tar -C ~/.cache/maintenant-lab/maintenant-build -xzf maintenant-controller.tgz
   ```

2. **Deploy** with the same inventory and mode, exactly as the first time:

   ```sh
   cd deploy/ha/ansible
   ansible-playbook -i inventories/prod/hosts.yml site-prod.yml -e ha_mode=sqlite/drbd
   ```

   This builds the cluster, starts the service on an empty data set and enrolls an agent on each
   node. Those new agent records live in that data set and disappear with it at the next step.

3. **Replace the data set**, on the node that runs the service, as root, after copying the backup
   to `/root/maintenant-backup`.

   `sqlite/drbd`:

   ```sh
   om maintenant freeze --wait
   om maintenant instance stop --rid app#0
   rm -f /var/lib/maintenant/maintenant.db-wal /var/lib/maintenant/maintenant.db-shm
   install -o maintenant -g maintenant -m 0600 /root/maintenant-backup/maintenant.db /var/lib/maintenant/maintenant.db
   install -o maintenant -g maintenant -m 0600 /root/maintenant-backup/shm_identity.json /var/lib/maintenant/shm/shm_identity.json
   om maintenant instance start
   om maintenant unfreeze --wait
   ```

   The database and the identity are written to the replicated volume, so the other node has them
   too. Remove the `-wal` and `-shm` files before copying: they belong to the empty data set, and
   SQLite would apply them to the restored file.

   `postgres/streaming`:

   ```sh
   om maintenant freeze --wait
   om maintenant instance stop --rid app#0
   runuser -u postgres -- dropdb maintenant
   runuser -u postgres -- createdb -O maintenant maintenant
   install -m 0644 /root/maintenant-backup/maintenant.dump /tmp/maintenant.dump
   runuser -u postgres -- pg_restore -d maintenant --exit-on-error /tmp/maintenant.dump
   rm /tmp/maintenant.dump
   om maintenant instance start
   om maintenant unfreeze --wait
   ```

   The standby replays the restore from the primary; nothing is needed on it. The telemetry
   identity came back with step 1: the role installed it on both nodes.

4. **Give the agents their identities back**, on each machine that was rebuilt, as root:

   ```sh
   systemctl stop maintenant-agent
   install -m 0600 identity.json /var/lib/maintenant-agent/identity.json
   rm -f /var/lib/maintenant-agent/spool.db*
   systemctl start maintenant-agent
   ```

   The spool only holds samples taken under the identity of step 2, which the restored server
   does not know. Between steps 3 and 4 the agents of step 2 are refused by the restored server
   and restart every second, logging `agent not found` and `too many connection attempts`: that
   stops once their identity is back.

5. **Run the playbook once more**, as in step 2. It checks that the service answers, reports
   the edition it runs, and checks that every agent reports in. It restarts nothing, unless a
   newer release came out since step 2: then it installs it, as an update would.

### What comes back

- The monitors, heartbeats, channels and triggers, under the same ids. A heartbeat keeps its ping
  token, so the jobs that ping it need no change.
- The telemetry identity: the deployment reports as the same instance.
- The licence: the same key gives the same status, edition and expiry.
- The agents, under the same ids, names and enrolment dates, provided their `identity.json` came
  back (step 4). An agent records its identity on its own machine, and the server only knows the
  public half. An agent on a machine that was not rebuilt still has its file and reconnects by
  itself once the service runs again.

An agent whose machine was rebuilt without its `identity.json` cannot reconnect as itself: it
generates a new key pair, the restored server does not know it, and its enrolment token belongs to
the data set step 3 discarded. Run the playbook again (step 5): the `maintenant_agent` role
creates a new token on the restored server, and the agent enrolls as a new agent. Its old record
stays in the list as offline, with its history; delete it in the interface or with
`DELETE /api/v1/agents/<id>` once you no longer need it.

What is not in the backup is lost: the alerts, pings and samples recorded after it was taken.

Checked on the test bench in both modes: a backup taken while the service ran, the four machines
destroyed and rebuilt, then this procedure. The agents (ids, names, enrolment dates), the
monitors, the heartbeats with their ping tokens, the channels, the triggers, the telemetry
identity and the licence status read through the API were the same as before the backup. An
agent restored without its `identity.json` enrolled as a new agent, as described above.

## Upgrades

### Updating the kernel

The DRBD 9 module is built out of tree for each kernel. A kernel that boots without its
module leaves the node with the in-tree DRBD 8.4, and no replication. Update one machine at
a time, with the service moved away from it, and check the module **before** you reboot.
This procedure has not been replayed as a scenario.

Before you start, both nodes must be healthy (see [Check the result](#check-the-result)):
no resynchronisation running, the arbitrator and the relay up.

1. If the node holds the service, `om maintenant switch` and wait until the service is up on the other node.
2. Install the new kernel and watch the `dkms` output: it must build `drbd` for the new kernel version.
3. Before rebooting, check that the module exists for the new kernel:

    ```sh
    dkms status
    modinfo -k <new kernel version> drbd | grep '^version:'
    ```

    `dkms status` must list `drbd/9.2.20` as `installed` for the new kernel, and `modinfo` must report a `9.2` version. An `8.4` answer is the in-tree module: the build is missing. Install `linux-headers-<new kernel version>` and run `dkms autoinstall -k <new kernel version>`, and do not reboot until the check passes. A new kernel that `drbd-dkms 9.2.20` cannot build against has to wait for a pinned DRBD that can, which is a version change (see below).
4. Reboot. When the node is back, `cat /sys/module/drbd/version` must start with `9.2`, `drbdadm status maintenant` must show both disks `UpToDate` and the connection `Connected` (the node resynchronises from the holder first, which can take a while), `om mon` must show both nodes, and the `node_alive` and `heartbeat_alive` alerts should have arrived.
5. Only then move to the other node: `om maintenant switch` to the updated node, and repeat from step 2.
6. Do the arbitrator last, in `sqlite/drbd` too, since it carries the diskless vote. While it is down the nodes still hold 2 votes out of 3, but a second fault would not be survived, and `arbitrator_down` alerts fire. Do not do it while a node is degraded.

Do not let the machines reboot into a new kernel by themselves: automatic updates
followed by an automatic reboot skip the check in step 3. The roles pin `drbd-dkms` and
`drbd-utils`, not the kernel.

In `postgres/streaming` there is no module. Do the same, one node at a time with the
service moved away, and wait until `maintenant-pg-state` shows the rebooted node as a
`standby` with `"receiver": "streaming"` before you switch.

### Updating the orchestrator

The om3 release lives in `group_vars/all/versions.yml` (`opensvc_version` and
`opensvc_package_version`) and nowhere else. What the `opensvc` role does with it: it writes
an apt pin (`/etc/apt/preferences.d/opensvc`, priority 1001) on that exact package version,
installs `opensvc-server=<version>` (downgrades allowed), checks that `om --version` names
the pinned release and refuses to go on otherwise, then makes sure the daemon is enabled
and running. The `opensvc_relay` role does the same on the arbitrator.

Every figure in this guide belongs to the pinned release. A different release has no
report behind it: the project replays the whole campaign on every change of a version,
because a release candidate can change the cluster's behaviour (OpenSVC asked to step back
from rc53 to rc47 on 2026-10-27 after a DRBD regression, and rc62 replaced rc47 on
2026-11-11). Try a new release on a cluster that is not your production first.

The procedure, one machine at a time. It has not been replayed on the bench, which has
only ever been rebuilt on a new release; and whether two release candidates can share one
cluster during the update is not documented by OpenSVC.

1. Read the changelog of the target release in [om3's CHANGELOG](https://github.com/opensvc/om3/blob/main/CHANGELOG.md), and change the two values in `versions.yml`.
2. Check that the cluster is healthy (see [Check the result](#check-the-result)).
3. Start with the node that does not hold the service. Install the new package on it (`apt-get update`, then `apt-get install --allow-downgrades opensvc-server=<opensvc_package_version>`), then confirm `om --version`, `om node list` (both nodes), `om daemon hb list -o json` (every heartbeat beating) and `om mon` (arbitrator up).
4. `om maintenant switch` to the updated node, and check the service and the health endpoint.
5. Update the other node the same way.
6. Update the arbitrator last.
7. Run `site-prod.yml` again. It verifies on each machine that the pin and the release are the ones in `versions.yml`, and that the quorum settings, the relay and the service are in place.

Stop at the first step that does not give the expected state, and move the service back
to the node that is still on the old release.

### Updating the binary

An update is a normal run of the deployment playbook: it installs the latest release. There is
no separate update script: the roles that deployed the cluster are the ones that update it.

#### What the playbook does

- It downloads the binary of the latest release, or of the tag `maintenant_release_tag` names,
  verifies it as on the first run, and copies it to `/usr/local/bin/maintenant` on both cluster nodes.
  The node that does not run the service gets the new binary too, so a later failover starts the
  same version.
- When the binary changed, on the node that runs the service, and only there, it asks OpenSVC to restart the product:
  `om maintenant instance restart --rid app#0`. The product is never started or stopped outside
  OpenSVC. The address, the volume (`sqlite/drbd`) and PostgreSQL (`postgres/streaming`) are not
  touched, and the service does not move.
- The agents run the same binary. The playbook copies it to every machine that runs an agent and
  restarts the agent there. Each agent keeps its identity in `/var/lib/maintenant-agent` and
  reconnects under it.
- A run that finds the release already installed restarts neither the product nor the agents.

#### Procedure

1. Check that the cluster is healthy before you start: both nodes up, the service up on one of
   them, the copy of the other node up to date.

   ```sh
   ssh node-a sudo om mon
   curl -fsS http://<service address>:8080/api/v1/health
   ```

   In `sqlite/drbd`, `drbdadm status maintenant` on either node must show both disks `UpToDate`.
   In `postgres/streaming`, the standby must be streaming (`/usr/local/sbin/maintenant-pg-state`
   on the standby).

2. Take a backup (see Backup and restore). An update may apply schema migrations, and an older
   binary refuses a schema written by a newer one: the backup is the way back.

3. On the control machine, update the checkout to get the roles of the new release, and
   export your licence key:

   ```sh
   git pull
   export MAINTENANT_LICENSE_KEY=...
   ```

4. Run the playbook, from `deploy/ha/ansible`, with your inventory and your mode:

   ```sh
   cd deploy/ha/ansible
   ansible-playbook -i inventories/prod/hosts.yml site-prod.yml -e ha_mode=sqlite/drbd
   ```

   The run takes a few minutes, almost all of it checking the cluster.
   The service is unavailable only while the product restarts, near the end of the
   "Install the product and declare the service" play.

5. Check the version the service runs and that the agents are back:

   ```sh
   curl -fsS http://<service address>:8080/api/v1/health | jq .version
   curl -fsS http://<service address>:8080/api/v1/agents | jq '.agents[] | {label, agent_version, connection_state}'
   ```

#### What to expect

Measured on the test bench, five updates per mode, with a request every 100 ms on the service
address:

| Mode | Unavailable, median | Unavailable, worst |
|---|---|---|
| `sqlite/drbd` | 0.8 s | 0.8 s |
| `postgres/streaming` | 0.9 s | 1.2 s |

No acknowledged write was lost. The new binary started once, found no pending migration and
applied none, and an alert that was active before the update stayed active under the same id:
the restart neither raised it again nor sent its notification a second time. The telemetry
identity, the licence and the agent identities did not change.

Each agent restart shows in the alert history as an agent `disconnected` alert, opened and
resolved within the same second, followed by its `reconnected` record.

When the new version carries schema migrations, the first start applies them before the API
answers, so the outage grows by the time they take. They are applied once, under a lock held in
the database; a later failover finds nothing to apply.

#### Why the product restarts in place instead of moving

The product runs on one node at a time, so no update can avoid an outage: the old process has to
stop before the new one starts. Restarting in place keeps that outage to the stop and start of
the binary. Moving the service to the node that already has the new binary (a rolling update)
adds the whole switchover: stop, then in `sqlite/drbd` unmount, demote and promote the volume, in
`postgres/streaming` demote the primary, promote the standby and rebuild the former primary. On
the same bench a requested switchover leaves the service unreachable for 5.4 s in `sqlite/drbd`
and 5.8 s in `postgres/streaming` (median of three, 5.5 s and 5.9 s at worst), against 0.8 s and
0.9 s for the in-place restart, and it leaves the service on the other node. The in-place restart
is also the smaller change: only the product process is replaced.

#### If the new binary does not start

OpenSVC restarts `app#0` twice, then moves the service to the other node, which has the same
binary and fails the same way. The playbook stops with "maintenant failed to start" and the last
lines the product wrote. Set `maintenant_release_tag` to the previous release in
`inventories/prod/group_vars/all.yml` (or pass `-e maintenant_release_tag=v1.11.0`) and run the
playbook again: it installs that binary and restarts the product on it. If the failed
version had already migrated the schema, the previous binary refuses it: restore the backup taken
in step 2.

## Variants not played on the bench

The two variants below are documented, not measured. The repository has no service
template for them and the bench never ran them. Their figures are not in this guide.

### PostgreSQL external, shared by both nodes

The service has no storage resource: only the service address and the application, with
`MAINTENANT_DATABASE_URL` pointing at a PostgreSQL 14 or newer that you already operate
(see [PostgreSQL storage](postgresql.md)). That is the `ip-only` service with a database
URL added, for instance `-e maintenant_database_url=postgres://...` with `ha_mode=ip-only`.
Expect these consequences:

- **The database's availability becomes yours.** The cluster moves the binary and the address; it cannot move a database it does not run. If PostgreSQL is down, the binary reports `storage.connected: false` and the service is degraded, and nothing in the cluster fixes it.
- **Its failover is not under the cluster's quorum or fencing.** The arbitrator, the fencing and the selective vote know nothing about it. A database failover and a cluster failover can happen at different times. Point the URL at the provider's failover endpoint (a name or an address that follows the primary), so that the binary reconnects after a database failover without a change on your side.
- **The RPO and the recovery time are the provider's.** The roles measure neither. Managed offerings publish their own (the documentation of Amazon RDS Multi-AZ, OVHcloud and Scaleway, read in August 2026, gives failover times from about 10 s to two minutes).
- **The state root is local to each node.** The licence cache and the telemetry identity are files under it. The roles install one common telemetry identity only in `postgres/streaming`, so here the identity differs between the nodes and a failover changes the instance the deployment reports as. The agents' identities are in the database and follow.

### Shared block storage (iSCSI, SAN) with fencing

One LUN, visible to both nodes, with a local file system on it (ext4 or XFS) that the
service mounts on one node at a time. SQLite works on it, because the file system is
local to the node that mounted it, which is what NFS and SMB are not. The RPO is the
array's.

The service has the shape of the `sqlite/drbd` one: `ip#0`, a disk resource, `fs#0`
mounted on the state root, then `app#0` (see
[`maintenant-sqlite-drbd.conf`](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/opensvc/maintenant-sqlite-drbd.conf)), with
the DRBD resource replaced by the LUN.

**Fencing stays mandatory.** A file system mounted by two nodes is corrupted, and a node
that froze or lost the network can wake up and write after the survivor has mounted the
LUN. Only one of two things stops it: the survivor powers the other node off before it
mounts, or the array refuses the other node's I/O with SCSI-3 persistent reservations
(om3 shares the `scsireserv` keyword with 2.1). The arbitrator, the quorum and the relay
of this guide apply unchanged. The `ha_fencing_*` variables are required by the roles
whatever the storage.

## OpenSVC 2.1 and om3

The deployment targets om3, the Go rewrite of OpenSVC, and not the 2.1 Python agent. The
comparison below was established in August 2026 against om3 rc31, 2.1 branch `b2.1` and
the om3 book, and is completed with what the pinned rc62 showed on the bench.

### Resource types the services use

| Resource | 2.1 | om3 | Verdict |
|---|---|---|---|
| Service address (`ip`) | `ip.host` | `resiphost`; `alias=true` by default, the `dns_*` keywords are gone | parity |
| DRBD (`disk` type `drbd`) | `disk.drbd`: promote on start, demote on stop | `resdiskdrbd`: same keywords, `standby`, templates for DRBD 8 and 9 | parity in function, rewritten. The driver handles neither a split brain nor an `Outdated` copy, and its default DRBD 9 template has no `quorum` option, so the roles write the resource file themselves. |
| File system (`fs`) type `ext4` | `fs` | `resfshost`, with `fsck` where supported | parity |
| Application (`app`) type `forking` | `app.forking` | same keywords (`start`, `stop`, `check`, `retcodes`, `cwd`, `user`, `environment`) plus `status_log` | parity with changes: the `kill` keyword is removed (om3 kills any process carrying the object's identifiers) and `OPENSVC_SVCNAME` is gone |

Other differences met: `monitor_action` is `none` by default in om3, `stonith#<node>.command`
replaces `cmd`, the 2.1 JSON-RPC API is removed, and `restart_delay` defaults to 500 ms.
The bench has played all four resource types on rc62.

### Arbitration

om3 decides from its heartbeats, which say whether a peer is alive, and from the quorum,
which says whether a node that lost its peer may go on. A node forgets a peer only when
every heartbeat stream from it is stale (15 s by default, heartbeats every 5 s), and only
then counts the votes.

- `cluster.quorum` is **off** by default. With it off, a split cluster logs "cluster is split, ignore" and both sides start the service. The roles turn it on, through `om cluster config`, and set `node.split_action=reboot` on each node.
- The arbitrator is any HTTP(S) endpoint or TCP port. 2.1 required an OpenSVC agent with a shared secret.
- om3 counts **any HTTP response** from the arbitrator as a vote, a 403 or a 500 included. Only a transport error (refused connection, connection closed without a response, TLS failure, the check's timeout of about 1.67 s) withholds it. So the arbitrator refuses a vote by closing the connection.
- With two nodes and one arbitrator, a node alone needs the arbitrator's vote to reach 2 out of 3. OpenSVC's keyword reference expects the arbitrators on the side of one segment ("same site, not same rack and power lines"). This deployment puts it on a third site, so that the survivor of either site wins, with two consequences. First, a partition between the sites leaves both nodes reaching the arbitrator. The relay heartbeat prevents that partition from splitting the cluster at all (OpenSVC's recommended setup, with both a relay and an arbitrator on the third site). Second, a **selective arbitrator** covers the double fault where the relay is down too: in `sqlite/drbd` it grants the vote only to the side that holds the up to date data, in `postgres/streaming` only to the node that is the primary or streams from it, and the other side reboots. In `ip-only` it grants every vote.
- The port of the arbitrator is written out in full (`http://<arbitrator>:1216/arbitrator`). om3's reference text and its CHANGELOG disagreed about the implicit port, 1214 against 1215.

[The README](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/README.md#arbitrating-between-two-sites)
tabulates the four setups (no third site, arbitrator only, relay only, both) and what
each does on a cut between the sites, on the loss of one site, and on the loss of the third.
Scenarios 5, 24 and 25 play them.

### The om3 documentation

As of August 2026, the om3 book had empty pages for `rosettastone`, `releasenotes`,
`commands`, `internals.daemon.quorum`, `changelog` and `template.conf`, and no migration
guide: om3's `CHANGELOG.md` is the migration guide. The 2.1 documentation is much fuller,
including its failover scenario tables. There is no OpenSVC example of an application with
a database on DRBD, none for PostgreSQL active/passive, and none for SQLite. Several points
here come from reading om3's source and from questions put to OpenSVC. This was not
re-checked for rc62, apart from the keyword reference for `arbitrator.uri`, which OpenSVC
has since corrected. The README documents what the deployment relies on.

### Falling back to 2.1

om3 has no GA release, and its release candidates change quickly. The project falls back
to 2.1 when any one of these happens:

1. a blockage on a resource type the services use (`ip`, `disk` type `drbd`, `fs`, `app` type `forking`) that OpenSVC support does not resolve within 10 working days;
2. a regression on a bench scenario that passed on the previous release, and that two successive release candidates do not fix;
3. a defect of quorum or fencing that can be reproduced on the bench.

The fallback is a complete reinstall of the three machines, not a step back: a cluster
that mixes 2.1 and om3 does not work (the compatibility level and the heartbeat
encryption differ, and the packages are not the same), and a full replay of the scenarios
follows it.

The service is stopped while the reinstall runs. Maintenant itself, PostgreSQL, DRBD and
their data are not touched: only the cluster manager around them changes.

#### Before you start

- Plan a maintenance window. The service is stopped at the start and started again on
  2.1 at the end, a few minutes later.
- Run the playbook from the machine you deploy from, in `deploy/ha/ansible`, with the
  same inventory you deployed with.
- You need the replication mode the deployment runs: `ip-only`, `postgres/streaming` or
  `sqlite/drbd`.
- The machines must reach `repo.opensvc.com` over HTTPS, where the 2.1 package is
  downloaded from.

You do not need the licence key or a build of Maintenant: the service is declared with the
settings the nodes already run with, read from `/etc/maintenant.env`.

#### Run the fallback

```sh
cd deploy/ha/ansible
ansible-playbook -i inventories/prod/hosts.yml fallback-21.yml -e ha_mode=postgres/streaming
```

Replace `postgres/streaming` with the mode you run. The playbook:

1. stops the service through om3, then removes om3 from the three machines: its packages,
   its apt repository, its configuration and its state;
2. installs the pinned 2.1 package on the three machines and starts the `opensvc-agent`
   unit;
3. joins the two nodes into one cluster, with a direct heartbeat between them;
4. turns quorum on, with the 2.1 agent of the third machine as the arbitrator and as a
   relay for a second heartbeat, and makes a node that loses the vote reboot;
5. declares the fencing callout on each node and checks it can reach the fencing device;
6. declares the service from the same template as on om3, checks that 2.1 validates it,
   starts it and waits until Maintenant answers on the service address.

The playbook stops at the first step that fails, with the reason. Running it again is
safe: once 2.1 is installed, it no longer removes anything.

#### Check the cluster

On either node:

```sh
sudo om daemon status
```

Both nodes are listed, `hb#1` and `hb#2` beat for the peer (`O`), and the arbitrator line
shows `O` on both nodes.

```sh
sudo om maintenant print status
```

The service is `up` on one node. Its overall status reads `warn`: 2.1 adds a `sync#i0`
resource that copies the configuration between the nodes over SSH, which this deployment
does not set up. The cluster replicates the configuration without it, so this warning
can be ignored.

```sh
curl -fsS http://<service address>:8080/api/v1/health
```

#### Move the service

```sh
sudo om maintenant switch --wait
```

The service stops on its node and starts on the other one. On the test bench, in
`postgres/streaming`, the health endpoint stayed unanswered for about 8.5 seconds and the
command returned after about 13.5 seconds; the standby was promoted and the former primary
came back as the synchronous standby on its own.

#### What you lose on 2.1

- **The selective vote.** On om3, the arbitrator only grants its vote to the node that
  holds the data. A 2.1 arbitrator answers every node that reaches it. If the two sites
  lose each other while the relay is down too, both nodes keep quorum. In `sqlite/drbd`
  the fencing callout still refuses to shoot from a node whose copy is outdated; in the
  other modes nothing prevents the passive node from fencing the active one.
- **The cluster alerts.** The alerts sent when the arbitrator, a heartbeat or a peer goes
  away rely on om3. They are switched off: watch `om daemon status` yourself, or have
  your monitoring read it.
- **Relay settings.** The relay heartbeat uses 2.1's defaults, a message every 5 seconds
  and a 15 second timeout, and is protected by the third machine's secret instead of TLS.

#### Going back to om3

No playbook does it for you. Stop the service (`sudo om maintenant stop --wait`), purge the
2.1 package on the three machines (`sudo apt-mark unhold opensvc`, then
`sudo apt purge opensvc`), delete `/etc/opensvc` and
`/var/lib/opensvc`, then play `site-prod.yml` as for a first deployment, with the same
mode.

## Related

- [`deploy/ha/README.md`](https://github.com/kolapsis/maintenant/blob/main/deploy/ha/README.md): the mechanics behind this guide, section by section
- [Run reports](https://github.com/kolapsis/maintenant/tree/main/deploy/ha/reports): the measurements, one directory per run
- [PostgreSQL storage](postgresql.md): the external database, and what must follow the instance
- [Agent Setup](agent-setup.md): enrolling and monitoring the other hosts
