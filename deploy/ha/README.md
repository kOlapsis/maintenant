# High availability: bench and reference deployment

This directory holds everything needed to build a two-node highly available Maintenant
deployment, and to prove it works: the Ansible roles, the OpenSVC service templates, the local test bench and the versioned run reports.

The same roles deploy the bench and the reference production. `site-lab.yml` and
`site-prod.yml` play them against their own inventory and fencing variable; `site-prod.yml`
leaves out the three bench-only plays (state trace, witness container, probes).
No throwaway script is ever required to deploy.

## Layout

| Path                                | Contents                                                                                                                            |
| ----------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `ansible/`                          | roles, `ansible.cfg`, inventories (`lab`, `prod`), shared versions                                                                  |
| `ansible/roles/opensvc/`            | om3 on the frozen release, and the cluster the nodes form                                                                           |
| `ansible/roles/opensvc_arbitrator/` | the third-site witness, which withholds its vote from a DRBD copy or a PostgreSQL standby behind a reachable primary, and the quorum settings the nodes hold |
| `ansible/roles/opensvc_relay/`      | the om3 relay on the third machine, and the relay heartbeat the nodes send through it                                               |
| `ansible/roles/fencing/`            | the callout a survivor runs to shoot its unreachable peer                                                                           |
| `ansible/roles/cluster_alert/`      | the om3 node hooks and the timer that alert the operator when a node loses or gets back the arbitrator, a heartbeat or its peer    |
| `ansible/roles/maintenant/`         | the binary (built on the bench, the release in production), the state root, the settings and, in server mode, the gRPC pair, one table for both the env file and the service |
| `ansible/roles/maintenant_check/`   | the application test the service runs: 0 alive, 1 degraded, 2 dead                                                                  |
| `ansible/roles/postgres_ha/`        | `postgres/streaming`: PostgreSQL primary and synchronous standby, promotion, anti-return lock, rebuild of the former primary        |
| `ansible/roles/drbd/`               | `sqlite/drbd`: DRBD 9 from the LINBIT packages, protocol C, flushes on, a split brain that disconnects and never discards a side, a diskless quorum vote on the arbitrator that freezes the writes of an isolated node |
| `ansible/roles/opensvc_service/`    | renders the mode's template, declares the service and waits for it to be up on one node                                             |
| `ansible/roles/opensvc_fallback_21/` | the fallback to OpenSVC 2.1, played by `ansible/fallback-21.yml`: om3 removed, then the cluster, its arbitrator, relay, fencing and service reinstalled on 2.1 |
| `ansible/roles/maintenant_agent/`   | an ordinary agent as a systemd unit on each node and on the measurement machine, enrolled with a one-time token                      |
| `ansible/roles/lab_witness/`        | Docker and the witness container whose resource history counts the samples a failover lost                                           |
| `ansible/roles/probes/`             | the three probes, built, shipped and kept running on the measurement machine                                                        |
| `ansible/roles/lab_inventory/`      | the bench's trace of every file the product writes, a systemd unit on each cluster node started before om3                          |
| `opensvc/`                          | service templates, one per replication mode                                                                                         |
| `split-brain.md`                    | the manual resolution of a DRBD split brain in `sqlite/drbd`, whose side to keep `lab status` names                                  |
| `lab/`                              | bench topology, provisioning, `lab` CLI, scenarios and probes                                                                       |
| `lab/lab`                           | the single entry point: `up`, `down`, `status`, `chaos`, `heal`, `run-all` (one scenario with `--scenario <n>`), `giveback`, `inventory` |
| `lab/inventory`                     | the state inventory: the trace the nodes record, the file trees compared, the verdict                                               |
| `lab/scenarios/`                    | the twelve scenarios of the bench plan, plus the mode-specific ones                                                                 |
| `lab/probes/`                       | the measurement probes (availability, writes, observer), in Go                                                                      |
| `reports/`                          | versioned run reports, one directory per run                                                                                        |

## Where the authority lives

- Design and build order: [`specs/030-ha-opensvc/plan.md`](../../specs/030-ha-opensvc/plan.md)
- Requirements: [`specs/030-ha-opensvc/spec.md`](../../specs/030-ha-opensvc/spec.md)
- Contracts: [`specs/030-ha-opensvc/contracts/`](../../specs/030-ha-opensvc/contracts/):
  the `lab` CLI, the run report format, the OpenSVC service, the binary settings
- Operator guide: [`docs/guides/high-availability.md`](../../docs/guides/high-availability.md)

## Driving the bench

```sh
deploy/ha/lab/lab up --mode sqlite/drbd
deploy/ha/lab/lab up --mode sqlite/drbd --no-licence
deploy/ha/lab/lab status --json
deploy/ha/lab/lab down
```

`up` takes `--mode <mode>` and `--no-licence`, in either order. It reaches the machines through the Ansible inventory and nothing else, so replaying the campaign elsewhere means pointing `LAB_INVENTORY` at another inventory. `status` exits 0 only when the bench is green, which is what makes `up` self-checking.

The host needs KVM with nested virtualisation (check with `kvm-ok`), libvirt, `qemu-img`,
an ISO builder (`genisoimage` or `xorrisofs`), `jq`, `ssh`, `ansible-core`, the python
libvirt binding and the `community.libvirt` collection:

```sh
sudo apt install qemu-kvm libvirt-daemon-system python3-libvirt qemu-utils xorriso jq
ansible-galaxy collection install -r deploy/ha/ansible/requirements.yml
```

The bench runs as the invoking user, never under `sudo`. That user belongs to the `libvirt` group and has an SSH key pair, `~/.ssh/id_ed25519` unless `LAB_SSH_KEY` names another private key (its `.pub` beside it): cloud-init installs that key on the four machines and the bench reaches them with it.

What an ordinary user cannot do is prepared once, with `sudo`, which asks for your password once (run it as yourself, not under `sudo`):

```sh
deploy/ha/lab/lab host-setup
```

It creates the two image directories (`/var/lib/libvirt/images/mnt-lab` and `mnt-lab-base`, owned by the user), the `maintenant-fence` account, the callout that account is restricted to and its key, kept in `~/.local/share/maintenant-lab`. It is idempotent, and `down` leaves all of it in place. `lab up` checks each of these before touching anything and says to run `host-setup` when one is missing.

`up` builds the three networks and the four machines from `lab/topology.yml`, which is the single source of addresses, sizes and images. Each machine boots a qcow2 overlay on a cached Debian cloud image, configured by a cloud-init seed with static addresses matched by MAC. The two cluster nodes get a second disk, `/dev/vdb`, which is where the replicated state lives: DRBD backs onto it in `sqlite/drbd`, PostgreSQL puts its data directory there in the streaming modes. `down` undefines every domain and network and deletes the volumes; only the cached base image survives, being an upstream artefact rather than bench state.

Modes are `ip-only` (the default: service address failover, no replicated backend),
`postgres/streaming`, `sqlite/drbd` and `postgres/drbd`.

`maintenant_binary_source` decides where the binary comes from. The lab inventory sets `build`: the `maintenant` role builds a static binary from the checkout with Docker on the control machine (`make frontend`, then `go build` inside `golang:1.26-alpine`), so the bench tests the source it runs from. Production keeps the default, `release`: the role reads the latest release of `kOlapsis/maintenant` on GitHub (or the tag in `maintenant_release_tag`, for a rollback), verifies with cosign 3 that its `SHA256SUMS` was signed by the release workflow (`maintenant_release_skip_cosign` turns that off, never the sha256 check), downloads `maintenant-<tag>-linux-<amd64|arm64>` for the architecture of the nodes, refusing nodes that differ, and checks it against `SHA256SUMS`. Only the official release carries the public key a licence from license.maintenant.dev verifies against: a binary built elsewhere runs as Community. Either way the binary lands in `<maintenant_build_dir>/maintenant`, which the `maintenant` and `maintenant_agent` roles copy to the machines. A run that finds the same release restarts neither the product nor the agents; on the bench every build differs (the service worker of the interface is not reproducible), so every run restarts both once.

The bench needs no licence key. With `LICENSE_PUBLIC_KEY` and `MAINTENANT_LICENSE_KEY` exported, the binary is built with that public key and runs on that licence. Without `LICENSE_PUBLIC_KEY`, `lab up` creates once an ed25519 key pair of the bench, `~/.local/share/maintenant-lab/licence_ed25519.pem` (next to the fencing key, never regenerated), and the lab inventory turns on `maintenant_bench_licence`. The roles then compile the bench public key and an unreachable licence server (`127.0.0.1:9`) into the binary, sign on the control machine with `openssl` a Pro licence valid 30 days, and put it in the state root as `.maintenant-license` with `MAINTENANT_LICENSE_KEY=bench`. The binary loads it as its cache, fails to reach the server, and keeps the cached edition, which it neither rewrites nor deletes until it expires. In `postgres/streaming` and `ip-only` every node gets a copy in its own state root; in `sqlite/drbd` the copy lives on the volume, so it moves with the service; on a first deployment, before the service exists, the roles promote and mount the new volume on the first node just long enough to put it there, since the product refuses server mode without it. A licence a node already holds is kept as it is when the roles run again: signing again would change its dates. After 30 days the cache expires: `lab down` and `lab up` sign a new one. `site-prod.yml` and the production inventory never turn this on.

`run.json` records the edition the service runs (`versions.edition`). A Community binary refuses `--mode=server` ("server mode requires the personal edition"), and the inventories run the product in that mode so that one agent watches each machine. The default bench therefore needs at least Personal.

`lab up --no-licence` plays the bench without any licence. It passes no licence key to the product, turns `maintenant_bench_licence` off, runs the product as Community with `maintenant_mode=embedded`, and enrolls no agent: `site-lab.yml` and `site-prod.yml` apply `maintenant_agent` only when `maintenant_mode` is `server`, and `site-lab.yml` skips the witness container that only an agent can report. The choice is kept in `deploy/ha/lab/.state/no-licence` until `lab down`, and a later `lab up` without the flag deploys the default bench again. While that file exists, `run-all` does not ask the observer for the figures that come from agents: `telemetry_gap_s`, `telemetry_samples_lost` and `agents` are reported *not applicable* in every scenario and never decide a verdict. Everything else is measured as usual: `rto_ms`, `writes`, `alerts_induced`, `identities`, the measures on the nodes and the state inventory. The run is named `<date>-<mode>-no-licence`, so it does not replace the report of the licensed run of the same mode, and `run.json` carries `settings.licence: "none"`, which `lab report --compare` lists as a setting that differs from a licensed run.

## The frozen release

`ansible/group_vars/all/versions.yml` is the only place a version is chosen, and the
`opensvc` role refuses to go further if the node ends up running anything else: every
measurement is attached to a release, so a silent upgrade would quietly invalidate the
evidence. apt is pinned to the exact package version for the same reason.

The bench runs om3 **v3.0.0, its first GA, from the prod branch, on Debian 12**. It tags the same commit as rc81. Before the GA the bench followed the release candidates: rc47 from 2026-10-27 at OpenSVC's request, then rc62 from 2026-11-11, when the prod repository dropped every release older than rc55. As of 2026-10-26 it still ships only `opensvc-client` for trixie, so Debian 13 cannot host a cluster node. The uat branch is not used: evidence built on a pre-validation channel is worth less than evidence built on the channel OpenSVC promotes.

The campaign ran on rc30 until 2026-10-18. rc53 replaces it because the deployment now relies on two things rc30 does not have: `om <path> create --wait`, which returns once every daemon knows the object, and `om cluster enroll`, which adds a node from inside the cluster. rc53 also changes what the roles wait for: a created object is no longer frozen but flagged *stopped on purpose*, and only a start asked by the user lowers that flag, so the role ends the deployment with `om <path> start --wait`. Every report before 2026-10-26 was taken on rc30.

## Joining the cluster

The nodes join by enrollment, the procedure the om3 book describes for rc47 and later. The joining node creates a token with the join role (`om daemon auth --role join`), and the forming node runs `om cluster enroll --node <joining node> --wait`, which returns once the new node's heartbeat beats in the cluster. The token reaches the command through `OSVC_JOIN_TOKEN`, never on a command line. A node is enrolled by its name, which `/etc/hosts` pins on every node: the certificate om3 generates names the node, not its interconnect address.

Removing a node is the reverse: drain it (`om node drain --node <node> --wait`), then evict it from a node that stays (`om cluster evict --node <node> --wait`). An evicted node restarts as a single-node cluster with a secret of its own. The bench never removes a node; a failed node is repaired in place.

## Arbitrating between two sites

A two-node cluster spread over two sites has to tell two failures apart: the sites losing each other while both still run, and one site going away. om3 decides from its heartbeats, which say whether the peer is alive, and from the quorum, which says whether a node that lost its peer may go on. A node forgets its peer only once every heartbeat stream from that peer is stale (`daemon/hb/hbctrl/main.go`), and only then counts the votes. For a two-site cluster, OpenSVC recommends putting both a relay heartbeat and the quorum arbitrator on a third site. That gives four possible setups:

| Setup | The sites lose each other | One site is cut off | The third site is unreachable |
|---|---|---|---|
| 1. No third site | double start | double start | n/a |
| 2. Quorum arbitrator on the third site | double start | the node of the other site takes over | not split |
| 3. Relay heartbeat on the third site | not split | double start | not split |
| 4. Quorum arbitrator and relay heartbeat on the third site | not split | the node of the other site takes over | not split, reported in `om mon` |

1. **No third site.** A cut between the sites stops every heartbeat. Each node forgets the other and, with `cluster.quorum` off (om3's default), logs "cluster is split, ignore" and starts the service. The loss of a site looks the same from the survivor, and the node of the cut-off site, if it still runs, keeps the service: both start it. Turning quorum on does not help with two nodes and nothing else: a node alone holds 1 vote out of 2, which is no majority, so both run `node.split_action` and the service stops everywhere.
2. **Quorum arbitrator on the third site.** A node that lost its peer counts itself plus the arbitrator's vote, 2 out of 3. When a whole site is cut off, only the survivor reaches the arbitrator: it keeps quorum and takes over, and the cut-off node runs `node.split_action`. When only the link between the sites fails, both nodes still reach the arbitrator, and om3 counts any answer as a vote (see How om3 counts the vote): both keep quorum and both start. The third site alone being unreachable changes nothing, since the nodes still hear each other.
3. **Relay heartbeat on the third site.** Each node posts its heartbeat to the relay and reads its peer's back, so a cut between the sites leaves a path through the third site and nothing splits. When a whole site is cut off, the survivor stops hearing its peer on every path and, with no quorum, behaves as in setup 1: both start if the cut-off node still runs. The third site alone being unreachable leaves the direct heartbeat.
4. **Both.** A cut between the sites splits nothing thanks to the relay, so no vote is asked. A site cut off is settled by the arbitrator as in setup 2. When the third site is unreachable, the relay and the arbitrator go together, the direct heartbeat keeps the cluster whole, and `om mon` shows the relay heartbeat stale and the arbitrator down.

The table leaves fencing out. A survivor that fences its peer before starting prevents a double start whenever it reaches the peer's fencing device, which a cut between the sites usually cuts too.

Setup 4 still has one double fault: the relay down while the sites lose each other. Every heartbeat path is then gone, om3 splits, both nodes reach the arbitrator and both get its vote, as in setup 2.

The bench runs setup 4, with the selective arbitrator described below in place of an arbitrator that answers every request. In the data modes the selective arbitrator covers that double fault: it grants the vote only to the side holding the data, and the other side reboots (scenario 24). Scenario 5 plays the cut between the sites with the relay up, scenario 25 the third site unreachable, and scenarios 2, 3 and 23 the loss of the active site.

## The relay

The `opensvc_relay` role installs `opensvc-server` on the third machine with the install tasks of the `opensvc` role, so with the same pinned release and the same apt pin, and runs the daemon there as a standalone node. It never joins the cluster: it forms a single-node cluster of its own and serves the relay API on its listener, port 1215. The relay keeps in memory the last message each node posted, keyed by the user, the cluster id and the node name (`daemon/daemonapi/post_relay_message.go`), and a node reads its peer's message back (`daemon/daemonapi/get_relay_message.go`). The messages are encrypted with the cluster's heartbeat secret, which the relay does not hold, and a node counts its peer alive only when a message it reads decrypts as written by that peer (`daemon/hb/hbrelay/hbrx.go`).

The nodes send it through `hb#2`, of type `relay`, declared in `cluster.conf` next to `hb#1`, the unicast heartbeat om3 adds when it creates a cluster (`daemon/daemoncmd/main.go`). The role then waits until `om daemon hb list -o json` on each node shows the relay receive stream beating for every peer. `lab status` prints a `relay` line, `up` when every node hears its peers through the relay; any other value makes the bench degraded.

**Authentication.** Both relay endpoints require the `heartbeat` grant. The nodes log in with HTTP basic authentication as a user of the relay: the `usr` object `system/usr/relay` on the third machine, with `grant = heartbeat` and the password in its `password` key (`core/object/usr.go`). On the cluster, `hb#2.password` is a reference to a datastore key, `from system/sec/relay key password`, a `sec` object holding the same password; a `sec` object goes to every cluster node by default, so the role creates it once. The password is generated on the control machine like the PostgreSQL ones, in `opensvc/relay.password` under the build directory, and reaches `om` on its standard input, never on a command line.

**TLS.** The relay presents the certificate its listener generated, issued for its node name by the CA of its own single-node cluster, and the nodes verify it: `hb.relay.insecure` stays false. The role copies the relay's CA certificate (`system/sec/ca`, key `certificate_chain`, on the third machine) into `system/sec/relay-ca` on the cluster and sets `cluster.ca = system/sec/ca system/sec/relay-ca`, and om3 adds it to the authorities its clients verify servers against (`daemon/listener/certs.go`). The URL is `https://<relay name>:1215`, and `/etc/hosts` on each node maps that name to the third machine, since the certificate names the machine and not its address. `cluster.ca` is also the list of authorities the listener accepts client certificates from: a certificate the relay's CA signs authenticates against the cluster as the `usr` object its common name names. The bench creates no `usr` object on the cluster, so this opens nothing there; a deployment that adds users to the cluster widens what the third machine can sign for.

**Timing.** om3 raises the timeout of a relay heartbeat to at least `4 x interval + 1 s` (`daemon/hb/hbrelay/main.go`), because a node posts and reads once per interval. With om3's default interval of 5 s that floor is 21 s, and since a peer is forgotten only once its last stream is stale, the loss of a site would be detected 6 s later than today. The role therefore sets `hb#2.interval` to 3 s (`opensvc_relay_hb_interval_s`), which keeps the default 15 s timeout above the 13 s floor, and refuses an interval whose floor would exceed `hb.timeout`. The direct heartbeat keeps om3's defaults. A relay stream can still go stale up to one interval after the direct one, since the reader polls: the loss of a site may be detected up to 3 s later than with the direct heartbeat alone.

## The arbitrator

om3 ships `cluster.quorum` **off**. With it off, a split cluster logs "cluster is split,
ignore" and both sides start the service, which is the one outcome the bench exists to rule out. The `opensvc_arbitrator` role turns quorum on and declares the witness and `node.split_action=reboot` in `cluster.conf`, then waits until every daemon reports quorum on, the witness up and the split action set, and fails the run otherwise.

`cluster.quorum` has to go through `om cluster config`. om3 also accepts it in `node.conf` and reads it back from there, but the split decision only reads `cluster.conf`; the arbitrators are likewise reloaded only when the cluster configuration changes. A value read back from a file therefore proves nothing: the role and `lab status` read the daemon's own view.

The witness is an HTTP endpoint on the third machine, port 1216, path `/arbitrator`. The port is written out in full and always will be: up to rc30 the keyword reference said a portless TCP arbitrator uri implied port 1214 while the CHANGELOG said 1215. Since then the reference says it is the port of the cluster listener, `listener.port`, 1215 by default. An implicit port would still tie the vote to a setting of another component (FR-021).

### How om3 counts the vote

om3 v3.0.0 asks for the vote with a GET on `arbitrator#0.uri`. `checkURL` (`daemon/nmon/arbitrator.go`, line 208) returns the error of `client.Do` and never looks at the HTTP status: any response is a vote, a 403 or a 500 included. Only a transport error withholds it: connection refused, connection closed before any response (the client sees EOF), a TLS failure, or the check timeout. That timeout is `arbitratorCheckDuration`, a third of the daemon's ready duration of 5 s, about 1.67 s.

A node fetches the vote live when it forgets a peer, in `onForgetPeer` (`daemon/nmon/main_cmd.go`, line 362, votes read at line 404). That happens `hb.timeout` (15 s by default) after the last heartbeat it received on any stream, heartbeats being sent every `hb.interval` (5 s by default), so between 10 and 15 s after the link is cut. Both nodes ask, each on its own timer. Each counts its live peers, itself included, plus the arbitrator votes, out of the cluster nodes plus the arbitrators. With two nodes and one arbitrator, a node alone needs the vote to reach 2 of 3; without it, it runs `node.split_action`, `reboot` here. The same check also runs every 60 s, for status display only.

### Where the witness stands

The om3 keyword reference of `arbitrator.uri` places the arbitrators on the side of one segment: "In case of a real split, all arbitrators are expected to be unreachable from the lost segment. At least one of them is expected to be reachable from the surviving segment", and "Usually, this can be interpreted as: same site, not same rack and power lines." With that layout, a vote that answers whoever reaches it is enough: the segment that cannot reach the arbitrator loses.

This deployment puts the witness on a third site instead. With two nodes, a witness on site A means the loss of site A takes the witness with it, and the node on site B cannot reach quorum: failover is automatic in one direction only. A third-site witness lets the survivor of either site win the vote. The price is the inter-site partition: both segments still reach the witness, so a witness that grants every GET gives quorum to both. With the relay heartbeat that partition no longer splits the cluster (scenario 5); the vote is only asked when the relay is down too (scenario 24). In `sqlite/drbd` the passive node then takes over and fences the active node, the only one with an `UpToDate` copy. The `Outdated` refusal of the fencing callout (below) stops that shot, and the witness itself now refuses the vote in that case. In `postgres/streaming` the standby would likewise promote and fence the primary; the witness refuses that vote too.

### The selective vote

With the relay up, an inter-site partition never reaches the vote: the selective vote is the second line of defence, for the partition that happens while the relay is down.

The `opensvc_arbitrator` role runs a small Python 3 HTTP server (standard library only, `files/arbitrator.py`) as the systemd unit `opensvc-arbitrator`, in place of the nginx site the role used to install. For each GET on the vote path it identifies the requester by its source address, mapped to its inventory name from the `ansible_host` of each node of `opensvc_cluster`, then applies the rule of the deployment mode. The role writes that rule into `/etc/opensvc-arbitrator.json` as `backend`, from `ha_mode`: the DRBD rule in `sqlite/drbd`, the PostgreSQL rule in `postgres/streaming`, and none in the other modes, where every vote is granted.

Refusing means closing the connection without writing any response, so that om3 gets EOF and counts no vote; a 403 would count as one in v3.0.0. Every case a rule does not decide is granted with a 200, an unknown source address included: a rule only refuses when it can show that the requester is the side without the data while the side with the data is alive. Each request leaves one line in the journal: source address, node, decision, reason.

#### DRBD, in `sqlite/drbd`

The arbitrator reads `drbdsetup status --json <resource>` on the third machine, which is the diskless DRBD vote. It refuses the requester if and only if:

- the requester's `peer-disk-state`, as the third machine sees it, is not `UpToDate`, and
- another peer is `connection-state: Connected`, `peer-role: Primary` and `peer-disk-state: UpToDate`.

A requester absent from the resource, or a `drbdsetup` call that fails or exceeds 0.5 s, is granted.

Applied to scenario 24, the inter-site partition with the relay down, the primary is `UpToDate` and gets the vote; the cut secondary is `Outdated` while the primary is still connected to the third machine, gets none, lacks quorum and reboots. While the partition lasts it comes back, is refused again and reboots again, which is harmless: its disk is `Outdated`, so neither DRBD, the arbitrator nor `maintenant-fence --guard` lets it start the service. Once the partition heals it rejoins and resyncs on its own. `crash`, the other self-fencing action, leaves the node hung after the panic (`kernel.panic=0` on Debian) until someone power cycles it. When the primary is really lost, the third machine no longer sees a connected primary and the survivor gets the vote, whatever its disk state.

#### PostgreSQL, in `postgres/streaming`

The third machine holds no copy of the data, so the arbitrator asks the nodes. For each GET it runs one query on every cluster node, all at once, with `psql` from `postgresql-client` installed on the third machine:

```sql
SELECT pg_is_in_recovery(), coalesce((SELECT status FROM pg_stat_wal_receiver), '')
```

While another node P answers and is not in recovery (a primary), the requester R gets the vote only if it proves it holds the data or follows it: R answers and is the primary, or R answers, is in recovery and its WAL receiver is `streaming`. A standby whose `pg_stat_wal_receiver` has no row or a status such as `waiting` or `starting` is refused, and so is an R whose PostgreSQL does not answer: a standby rebooted by a partition can ask for the vote before its PostgreSQL accepts connections, and granting it then would let it fence the primary and promote a copy that stopped following it.

When no node answers as a primary, every requester is granted. An output that is not exactly `t|<status>` or `f|<status>` counts as no answer. `psql` runs with `-X -A -t -w` (no `psqlrc`, unaligned, tuples only, never a password prompt), and an output that does not match whole counts as no answer.

When the primary is really lost (scenario 10), it does not answer in time and the standby gets the vote. Refusing it there would be the worse error: with `split_action=reboot` the survivor would reboot itself and leave the cluster without a primary. Applied to scenario 24, the standby cut from its primary stops streaming while the primary still answers the third machine as not in recovery: the standby gets no vote, lacks quorum and reboots, and the primary gets the vote and keeps the service. Its PostgreSQL starts again at boot, `maintenant-pg-guard` letting a standby start, in recovery and unable to stream across the partition, so it is refused each time it comes back, until the partition heals.

The query runs as `maintenant_arbitrator`, a read-only role the `postgres_ha` role creates on the primary at the end of its bootstrap, on every run: `LOGIN`, member of `pg_monitor`, and `default_transaction_read_only = on`. `pg_monitor` matters: without `pg_read_all_stats`, which it includes, PostgreSQL shows every column of `pg_stat_wal_receiver` but `pid` as NULL, and a streaming standby would read as not streaming. Physical replication carries the role to the standby. Its password is generated on the control machine like the replication password, in its own file, `postgres/maintenant_arbitrator.password` under the build directory. `pg_hba.conf` on both nodes admits it from the third machine's `ansible_host` only, on the `postgres` database, with `scram-sha-256`. On the third machine it lives in `/etc/opensvc-arbitrator.pgpass`, mode 0600, owned by root, which the unit runs as.

om3 waits about 1.67 s for the answer (see above) and counts no vote past it, so the decision must come back well before. libpq cannot bound it: it raises any `connect_timeout` below 2 s to 2 s, and a node that drops packets, as a partition or a destroyed machine does, never refuses the connection. The arbitrator therefore passes `connect_timeout=1` only as a backstop and bounds each `psql` itself, with a subprocess timeout of 0.5 s after which `psql` is killed and the node counts as not answering. The nodes are queried in parallel, one thread each, so a decision takes about 0.5 s at worst whatever the number of silent nodes. Queried one after the other, a silent primary and a silent requester would already take 1 s; left to libpq's floor, 4 s.

### Timing

The rule reads DRBD's view at the moment of the GET, so DRBD must have noticed the cut, and outdated the cut side, before om3 asks. On an idle connection DRBD notices a silent peer after at most `ping-int` + `ping-timeout`, 10 s + 0.5 s with the defaults: about the same time as om3's earliest detection. A run of 2026-10-27, played with the `Outdated` refusal disabled, shows how thin that margin is:

| Time (UTC) | Event |
|---|---|
| 18:08:19.67 | partition injected |
| 18:08:30.107 | DRBD on site-b detects the cut |
| 18:08:30.122 | site-b goes `Outdated` |
| 18:08:30.137 | `arb` logs `site-b: pdsk( UpToDate -> Outdated )` |
| 18:08:33.714 | om3 on site-b: `cluster is split, we have quorum: 1+1` |

The third machine knew who was `Outdated` 3.6 s before om3 asked, by luck of the heartbeat phase. The `drbd` role therefore sets `ping-int` to 3 s (`drbd_ping_int_s`, with `ping-timeout` kept at its default of 0.5 s, `drbd_ping_timeout_ds`) and refuses to deploy unless `ping-int + ping-timeout` stays below `hb.timeout - hb.interval`. These roles leave the direct heartbeat at om3's defaults, which `group_vars/all/opensvc.yml` declares for that check, 15 s and 5 s. The relay heartbeat only delays the vote, since the peer is forgotten once its last stream is stale, so the direct heartbeat sets the earliest moment om3 can ask.

The PostgreSQL rule has the same constraint: it reads `pg_stat_wal_receiver` at the moment of the GET, so the cut standby must have stopped streaming before om3 asks. A primary that goes silent closes nothing, and the WAL receiver only gives up after `wal_receiver_timeout` without hearing from it, 60 s by default. The `postgres_ha` role sets it to 5 s (`postgres_ha_wal_receiver_timeout_s`) and refuses to deploy unless it stays below `hb.timeout - hb.interval`, 10 s with om3's defaults. Once the receiver has given up, the view shows no streaming receiver until a new one gets through to the primary, which it cannot do across the partition.

### Limits

- In `ip-only` the third machine reads no replication state and every vote is granted: an inter-site partition with the relay down still gives quorum to both segments, and the passive node fences the active one and takes the service (scenario 24).
- A node is recognised by the address it reaches the witness from, which must be its `ansible_host`, and its DRBD peer name (its hostname) must equal its inventory name, as on the bench. Otherwise its vote is always granted. In `postgres/streaming` the arbitrator reaches each node's PostgreSQL on that same address, which `listen_addresses` includes.
- If om3 asked before DRBD noticed the cut, both copies would still read `UpToDate` and both nodes would get the vote. The timing check above is what rules that out. The same holds for a standby still `streaming` in `postgres/streaming`.
- In `postgres/streaming` a node whose PostgreSQL is down for maintenance while the primary runs is refused by the periodic check too, so its om3 status shows the arbitrator down until PostgreSQL is back.
- A standby in recovery and not streaming while the primary answers, for instance one reconnecting after a restart of the primary, gets no vote, in the periodic check too: its status shows the arbitrator down until it streams again.
- A node resyncing (`Inconsistent`) while the primary is connected gets no vote, in the periodic check too: its status shows the arbitrator down until the resync ends, and the role's reachability check fails if a deployment runs during a resync.

### Proposed upstream

- Count only a 2xx response as a vote, and close `resp.Body`, which `checkURL` leaves open.
- Tell the periodic check from a split vote, and send the node name with the request, so that an arbitrator can decide without mapping addresses.
- Have the takeover that follows the loss of a peer consult the DRBD driver's start blocker, as the switch does in `imon/wait_destination.go`. Both appear between rc47 and rc53: in rc47 the switch goes through the driver's `PreMove`, and the takeover consults neither.

## Fencing

Before a survivor starts a service its peer was running, it shoots that peer. The `fencing` role installs the callout and declares it as `stonith#<node>.command` on every node. On the bench, the part that lives on the libvirt host (account, callout, key) is installed by `lab host-setup`; the role only checks it is there.

The mechanism itself is two inventory variables and nothing else, which is what lets the
same role serve the bench and a real deployment: `ha_fencing_command` shoots,
`ha_fencing_check_command` proves the mechanism answers. On the bench the nodes reach the libvirt host over SSH with a key restricted to a single forced command, and that command destroys the peer's domain; elsewhere the same two variables carry IPMI, a PDU or a provider API. Both are required: a deployment with no fencing is refused, not warned about.

Two things never happen quietly. A fence that cannot prove the peer went down exits
non-zero. om3 only logs that and starts the service anyway, so the callout also leaves `/var/lib/maintenant-fence/failed-<node>` behind, and `maintenant-fence --guard`, the blocking pre-start of `ip#0`, refuses to start the service while such a file exists (FR-024). A later successful fence of the same node removes it; otherwise the operator makes sure the node is down, removes the file and starts the service. And the role exercises the mechanism at deploy time with the check command: a cluster should not discover during an incident that it was never able to fence.

In `sqlite/drbd`, a node whose DRBD copy is `Outdated` neither fences nor starts, and leaves no mark. The peer that outdated it is alive and kept the DRBD quorum through the diskless vote, so it keeps the service. This is the inter-site partition with the relay down (scenario 24): both nodes still reach the witness, and if the witness granted the vote to both sides, the passive node would shoot the only node holding the data. The selective vote (see The arbitrator) normally withholds it first; this refusal stays as a second barrier.

`DEFAULT.stonith=true` is the other half, and it lives on the service rather than the node: a failover service without it never calls the callout at all. The service templates carry it.

### Power off or power cycle

The bench fences by power off: `virsh destroy` leaves the peer down until someone starts it, and every measure in `reports/` was taken that way. A production deployment can choose a power cycle instead, as most fence agents do by default: the fenced node boots again, rejoins the cluster and resyncs from the survivor without anyone going to the machine.

A power cycle is still a power off first. `ha_fencing_command` must exit 0 only once the peer is confirmed off, and a failed power on must not fail the fence, since the peer did go down. `ipmitool chassis power cycle` alone does not prove that: it returns as soon as the BMC accepts the request. Write the three steps out:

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

Two consequences to accept before choosing it:

- The fenced node is back within a minute, every time. It must not start the service on its own and its copy must resync without overwriting an acknowledged write. om3 does not start a failover service already running elsewhere and `--guard` refuses a start after a failed fence, but this return has not been played on the bench yet.
- During an inter-site partition with the relay down, where both nodes reach the witness, the rebooted node comes back still cut from its peer, holds the quorum through the witness, and can fence the survivor in turn. In `sqlite/drbd` the `Outdated` refusal above stops this loop. In `postgres/streaming` the selective vote refuses the returning standby while the primary still answers the witness, but this return has not been played on the bench. In `ip-only` nothing does yet, so power off stays the safer choice there.

## Cluster alerts

The cluster can lose its arbitrator or one of its heartbeats while the service keeps running, and nothing then fails until a second fault turns that loss into an outage. The `cluster_alert` role tells the operator as soon as it happens (FR-026). Each node sends its own alerts:

| Alert | Sent when |
|---|---|
| `arbitrator_down` | om3 on this node reports the arbitrator `down` |
| `arbitrator_up` | it reports it `up` again, after an `arbitrator_down` |
| `heartbeat_stale` | a receive stream (`hb#N.rx`) no longer beats for a peer |
| `heartbeat_alive` | it beats again, after a `heartbeat_stale` |
| `node_stale` | no receive stream beats for a peer any more |
| `node_alive` | one beats again, after a `node_stale` |
| `split_action` | om3 publishes `NodeSplitAction`: this node lost the vote and is about to run its split action |

The send streams (`hb#N.tx`) are left out: a lost path shows on the receive side of both nodes.

**The alerts follow om3's state, not its events.** An om3 node hook runs one command at a time, and an event that arrives while the previous command still runs is dropped, not queued (`daemon/hook/main.go:212-220`, "command is too slow => skip exec"). The receive and send streams of a heartbeat flip in the same millisecond, and the split comes in the middle of such a burst. On the first bench run, one alert per event lost `heartbeat_alive` of `hb#2.rx` in scenario 25 and both `heartbeat_stale` of `hb#2.rx` and `split_action` in scenario 24, however fast the command returned. So the events only trigger a reconcile. `maintenant-cluster-alert` reads `om cluster status -o json` (the data `om daemon hb list` prints its rows from, `core/commoncmd/daemon_hb_list.go`): the arbitrators of this node, `.cluster.node[<node>].status.arbitrators`, and its streams, `.cluster.node[<node>].daemon.heartbeat.streams`. It then compares them with one state file per source under `/var/lib/maintenant-cluster/`. A source going down creates its file and alerts. Coming back removes the file and alerts. Anything else sends nothing. The state survives a reboot: a node that rebooted during an incident still reports the return.

Two things run the reconcile, under one `flock` so that two runs never alert twice:

- the hook `hook#cluster_alert`, in `node.conf`, on `ArbitratorError`, `HeartbeatStale`, `HeartbeatAlive`, `NodeStale` and `NodeAlive`. It returns at once and reconciles 3 s later, in the background. om3 publishes a heartbeat event before its status shows the change, which hbctrl copies into the daemon data on a 1 s ticker (`daemon/hb/hbctrl/main.go:209-291`). Returning at once also keeps the hook free for the next event. `ForgetPeer` is not listened to: it follows a `node_stale`, which already says it.
- the timer `maintenant-cluster-alert.timer`, every 15 s. om3 has no event for an arbitrator that answers again, and a hook only listens to the events of `AllowedEvents` (`daemon/hook/main.go:52`), so the return of the arbitrator is found here, at most 75 s after it answers: the next om3 check, every 60 s (`daemon/nmon/main.go:227`), plus the timer. The timer also catches anything a dropped event hid.

The streams are not judged in the first 30 s after the daemon started (`.daemon.started_at`). om3 starts every peer as not beating until its first message (`daemon/hb/hbctrl/peer_watcher.go`), and a restart would otherwise report every heartbeat lost then back. The arbitrators are judged at once. `arbitrator_down` carries the error of the `ArbitratorError` that triggered the reconcile, and an empty `error` when the timer found it.

**The split action has a hook of its own,** `hook#cluster_alert_split` on `NodeSplitAction` only, so the burst around a split never takes its turn. After the event om3 waits 1.7 s, then reboots the node without syncing anything (`daemon/nmon/main_cmd.go:425-433`, `splitActionDelay`). `maintenant-cluster-alert --split` therefore sends the alert synchronously: the journal line first, at priority `crit`, which journald writes to disk at once, then the POST with a 1.5 s timeout.

Each alert is one journal line under the tag `maintenant-cluster`, in the same `event=... key=value` form as the fencing callout, and a JSON POST to `ha_alert_webhook` when the inventory sets it:

```json
{"event":"heartbeat_stale","cluster":"maintenant","node":"site-a","at":"2026-11-14T10:00:00Z","peer":"site-b","hb":"hb#2.rx","text":"site-a: heartbeat hb#2.rx with site-b is stale"}
```

`event`, `cluster`, `node` (the node that saw it), `at` (UTC, the node's clock) and `text`, a one-line summary, are always there. The other fields depend on the event: `arbitrator` and `error` for `arbitrator_down`, `arbitrator` for `arbitrator_up`, `peer` and `hb` for the heartbeats, `peer` for `node_*`, `action`, `pro_voters` and `voting` for `split_action`. The same alert comes from every node that sees it: a lost arbitrator is reported by both nodes. `/etc/default/maintenant-cluster-alert` holds the cluster name and the webhook URL.

Any HTTP endpoint that accepts a JSON POST can take the alerts: an incident tool, a chat webhook that displays a `text` field, or a small relay that reshapes the body for a tool that wants another format. The POST has a 5 s timeout (1.5 s for the split action) and is never retried. A failure only leaves an `event=webhook_failed` line in the journal, so the journal stays the record. `ha_alert_webhook` is empty in the production inventory: the alerts then only reach the journal of each node, where any log shipper can pick them up.

Maintenant does not watch its own cluster, on purpose. It is the service the cluster keeps running: an alert about the cluster that has to go through it would be lost in the very failures it is about, such as a split in which the node holding Maintenant reboots. The nodes send the alerts themselves, with nothing but `sh`, `jq` and `curl`, whether the service runs or not.

om3 passes the event in the `EVENT` environment variable and no other variable, not on the standard input as its keyword reference says (`daemon/hook/main.go:177`). The script sets its own `PATH` and `HOME`.

On the bench, `ha_alert_webhook` points at a receiver on the measurement machine (see The probes), and scenarios 24 and 25 fail when an alert they expect never arrives.

## Storage that stops answering

Scenario 26 keeps the binary running while its storage stops answering (FR-029). `/api/v1/health` keeps answering 200 and reports the outage in `storage.connected` (FR-030); the application test then returns 1, degraded, which the service counts as up. Degraded never moves the service by itself: the storage resource is what acts, or nothing does.

- **postgres/streaming**: every PostgreSQL process of the primary stopped by `SIGSTOP`. `storage.connected` turns false within 15 s. `app#pg` goes down when its check cannot connect (3 s connect timeout), and om3 restarts it in place. The promotion step finds the unit active but the server silent (`unresponsive`), kills the unit with `SIGKILL`, the unit otherwise waiting up to an hour for a server deaf to `SIGTERM`, and refuses; the next restart starts the primary again through crash recovery. Measured on 2026-11-15: writes interrupted 13 s, 0 of 130 lost, no failover. When the restart fails, om3 switches to the synchronous standby. Without the connect timeout, the promotion step waited on the silent server for as long as it stayed stopped (5 min 53 s measured), and the service never moved.
- **sqlite/drbd**: the state volume frozen by `fsfreeze`. The binary sees nothing, since the SQLite ping does not touch the disk, and its writes wait until the volume thaws. om3 sees nothing either: the `fs#0` write check calls `setxattr` on the mount point without a timeout (only the read check is bounded, by `stat_timeout`, and it runs only when the write check is disabled); the first status run stays blocked in the kernel holding the status lock, and every later one fails on that lock after 30 s. The v2 agent did the same. Measured on 2026-11-14: no failover, 0 of 71 writes lost, writes blocked 72 s, everything back once thawed. A frozen volume is an operator action, a snapshot for instance; a failing DRBD backing disk is detached and served by the peer instead.

## Support data

Every cluster node carries `sos`, and journald writes to disk every second instead of every five minutes, so a fenced node keeps its last logs. When a bench verification fails, `lab` keeps om3's view (`om mon`, `om <service> status`) and a sosreport of each node in the report, under `om/` and `sos/`; a node that is down at that moment gets its sosreport after the repair. The sosreport is the one OpenSVC support asks for, `sos report --enable-plugins opensvc --all-logs`. Its OpenSVC plugin copies `/var/lib/opensvc/sec`, the private key of the cluster CA included: look at what an archive holds before it leaves the bench.

## The loss window of `synchronous=NORMAL` in `sqlite/drbd`

The role refuses `sqlite/drbd` below `MAINTENANT_SQLITE_SYNCHRONOUS=FULL` (FR-017). At `NORMAL`, SQLite acknowledges a commit before the write-ahead log reaches the disk, so DRBD never sees it when the node dies, and the survivor starts without it.

Measured on 2026-10-18 by playing scenario 2 (`virsh destroy` of the active node) 20 times in `sqlite/drbd`, with `NORMAL` set by hand in `app#0.environment` and the writes probe at one record every 100 ms:

| | per repetition, over 20 |
|---|---|
| Acknowledged writes lost | 3 to 7 (7 in 12 runs, 6 in 7 runs, 3 in one) |
| Loss window | 0.3 to 0.7 s, 0.7 s in 12 runs |
| Service back on the address | 22.6 to 26.0 s |

The window is the time the lost writes cover, at 100 ms per write, read from the probe's journal. Every repetition lost writes, and they were always the last ones acknowledged before the crash, contiguous, never an older or isolated record. Nothing else failed. The same scenario at `FULL` loses nothing (SC-002). The figure holds for this write rate on the bench machines; the bench does not show what bounds it, so a heavier load or slower storage can widen it.

To replay the measurement, set `NORMAL` in the service environment and restart the application, then run `lab run-all --scenario 2 --repeat 20`. The role's guard does not allow it, so it is changed outside Ansible, and set back to `FULL` afterwards:

```sh
v=$(sudo om maintenant config get --kw app#0.environment | sed s/SYNCHRONOUS=FULL/SYNCHRONOUS=NORMAL/)
sudo om maintenant config update --set "app#0.environment=$v"
sudo om maintenant restart --rid app#0
```

## The probes

The probes' journals grow from `lab up` to `lab down`, and the observer and the writes probe read theirs whole at each repetition, on a measurement machine of 1 GiB without swap. Run `lab down` then `lab up` between two campaigns, for instance before each `run-all --repeat 20`, so every campaign starts with empty journals.

All three run on the measurement machine, outside both sites, and both keep running from `lab up` to `lab down`: no scenario ever restarts them. They are Go programs built like the product binary is, and CI compiles and lints them with the rest of the backend, because every figure in a run report comes out of them.

**availability** issues one request every 100 ms on the service address and writes one ndjson line per request. Each line carries a wall clock stamp, to line up with the other logs, and a monotonic offset, which is the one that can be trusted to measure a duration. The cadence is held even while requests hang, since an outage is exactly when they do.

**writes** sends numbered records through the API and journals what the server answered for each: acknowledged, refused, or unknown when no answer came back. After recovery it reads 
every record back and compares. Only acknowledged records that are missing count as loss. A write that never left the machine is refused and cannot be a loss; a write that left and got no answer is unknown, counted neither as loss nor as success, because nobody can say whether it committed.

The record is a heartbeat ping: the pings table is append-only, uncapped, and is the busiest write path the product has, so the instrument writes the way the product does. The server answers the id of the ping it stored; the journal keeps it and the read-back looks for it. The product never stores a ping body, so the id is the only handle on a record. The heartbeat the role creates has a period of a day, so it can never fall overdue inside a scenario and can never show up among the alerts the failover caused.

**observer** polls the telemetry and the active alerts once a second, and produces the two figures that are reported beside the write loss and never mixed into it. The telemetry hole is a duration plus the number of samples missing from the stored history, counted against the cadence read from that history rather than an assumed one. A hole is not data loss: samples were never collected because the collector was moving, and counting them as lost writes would be a lie about the RPO. An alert counts as induced only when its subject was healthy just before the injection, so a monitor that was already failing does not become the failover's fault; without a reading from before the injection the summary refuses rather than blame everything on the failover.

The observer also reports whether the agents came back. The bench enrolls an ordinary agent on site-a, site-b and the measurement machine, which also runs a witness container whose stored history the samples are counted on. The agents expected back are those available just before the injection, minus the nodes that were down: a node whose boot id changed or could not be read during the repetition. Each expected agent must be available again within 90 s, under the same identity. An agent that comes back under a new id has re-enrolled, and that fails the repetition.

The measurement machine also runs `lab-alert-receiver`, a few lines of Python behind the `ha_alert_webhook` of the bench inventory. It appends every alert the nodes POST to `alerts.ndjson`, in the probes' state directory, as one line with the time it was received, and `run-all` reads it for the scenarios that list `cluster_alerts`.

`run-all` fails a repetition when a measure the scenario declares comes back empty or in error, rather than reporting it as n/a. A declared measure the bench cannot take yet is reported as `not_measured`.

All three units restart on their own if they die, and a probe picks up the numbering where its journal left off, so a crash costs a few records rather than the whole comparison. Each line also carries the `epoch` of the process that wrote it: `mono_ns` measures a duration exactly within one epoch, and across a restart only the wall clock is common ground.

## The state inventory

Everything the product changes must live under the state root, `/var/lib/maintenant`, which is what the service moves between the nodes (FR-031, FR-035). The bench proves it on every run.

Each cluster node runs `lab-inventory-trace.service`, installed by the `lab_inventory` role, enabled at boot and ordered before `opensvc-server`, so it already runs when the service starts there, including after the node reboots. It runs `lab/inventory record`, which keeps `fatrace` (fanotify) writing the file events of the command `maintenant` under `/var/log/lab-inventory`. The agent, `maintenant-agent`, is another command (`maintenant-agen` in the kernel) and is not traced. What `fatrace` 0.17 does on the bench kernel (6.1), checked on 2026-11-17, and what the recorder does about it:

- It marks the file systems mounted when it starts and never looks again: a file system mounted later, such as the DRBD volume a failover mounts, is not seen. The recorder watches the mount table (`findmnt --poll`) and starts a new set of tracers each time it changes, before stopping the old ones.
- It skips file systems that have no device, so `/run` and every other tmpfs are not traced. The recorder runs one more tracer from inside each tmpfs (`-c`), apart from those under `/dev`, `/run/user` and `/run/credentials`.
- It reports writes on the file (`W`, and `CW` for a file opened for writing and closed, which is all `touch` leaves), and creations, deletions and renames on the directory that holds the entry (`+`, `D`, `<`, `>`), not on the entry itself.
- `-C` compares the whole command name.
- It refuses to write to an output file that exists, so each tracer gets a new file.
- It keeps a descriptor open on every file system it traces, so the DRBD volume is busy when `fs#0` unmounts it. om3 then runs `fuser -kMm` on the mount point, which kills that tracer, and unmounts. The product is already stopped by then, and the recorder starts the next tracers as soon as the mount table changes; the unit itself does not restart. Measured on 2026-11-18: the stop of `fs#0` takes 150 ms with the kill. Any other unmount on a node finds the file system busy too: scenario 22 unmounts lazily, then waits for the tracer to let the volume go before it demotes it.
- A file deleted before `fatrace` resolves its name is reported as `(deleted)`, with no path; the creation and deletion events still name its directory, so the inventory drops those lines.

`run-all` takes the inventory of the whole run: it records a tree of the files the `maintenant` account owns outside the state root on each node (path, mtime and size, `/proc`, `/sys`, `/dev` and `/run/user` left out) before the first scenario and again after the last, and reads the trace of the run's window on each node. Every path the trace shows, and every file new or changed between the two trees, goes into `run.json` under `inventory.written`, by node. Any of them outside the state root, apart from `/dev/null` and the pseudo file systems, goes into `inventory.outside_volume`, named `node:path`, and fails the run; `/run` and `/tmp` count as outside. The scenarios that declare `inventory` (2, 3, 9 and 27) get the same verdict on the trace of each repetition.

The verdict is never `pass` on a trace that cannot be trusted: a node where the unit did not run at the start or at the end of the window, where it restarted while the node stayed up, or whose trace cannot be read, makes it `not_measured`, with the reason, and that fails the run too. A node that rebooted is fine: the unit starts again with it. A file found outside the state root fails the verdict even when the trace has a gap.

```sh
deploy/ha/lab/lab inventory                              # since the trace started on the active node
deploy/ha/lab/lab inventory --since '2026-11-17 10:00'
```

`lab inventory` lists the files the product wrote on the node that holds the service address and exits 1 when one is outside the state root. `lab inventory --self-test` proves it can fail: it writes `/var/tmp/lab-parasite` on that node as the product would, through a link named `maintenant` to `touch` (the kernel names the command after the link), and checks the inventory names it. It then removes the file and starts a fresh trace on that node, so no later inventory or run finds the parasite. Never run it during a `run-all`: the trace restart would make that run's inventory `not_measured`.

The limits: the verdict classifies paths, so a write under `/var/lib/maintenant` while the volume is not mounted there counts as inside (scenario 27 is the guard against starting there); a node destroyed abruptly loses the last seconds of its trace, which were not on disk yet, as its journal does; and the trace directory is never rotated, it lives as long as the machines do.

## Identities across a failover

A failover must not regenerate what identifies the deployment (FR-038, FR-044). The scenarios that move the service declare `identities`: before the injection and after the repair, `run-all` reads, on the node that holds the service, the telemetry identity (`instance_id` and `public_key` of `shm/shm_identity.json`), the licence the service reports (`status`, `edition`, `plan`, `expires_at`, `updates_until` of `/api/v1/license/status`) and a digest of the licence key the running process was given, and fails the repetition when one changed. The digest is compared and never written to the report; the private key is never read. `.maintenant-license` is not compared: it is a cache of the signed answer of the licence server, rewritten at each verification with a new date, so it differs from one node to the other without the licence changing. The agents are compared by `agents` (see The probes).

In `sqlite/drbd` the telemetry identity sits on the replicated volume. In `postgres/streaming` the state root is not replicated, and each node used to create its own identity on its first start, so a failover changed the instance the deployment reports as. The `maintenant` role now installs one identity on both nodes in that mode (`0600`, owned by `maintenant`): the one a node already holds, the first in inventory order, or a new one. It is kept on the controller beside the gRPC pair, under `~/.cache/maintenant-lab/maintenant-build/telemetry`, and the product is restarted where the service runs when its file changed.

## The data set must exist

The product refuses to start without an explicit state root: the role sets `MAINTENANT_STATE_DIR` and `MAINTENANT_REQUIRE_STATE_DIR=1`, and refuses a deployment that turns the guard off (FR-033). It also refuses a data set that holds no schema once `MAINTENANT_REQUIRE_EXISTING_DATA=1` is set (FR-036, FR-043): an unmounted volume, an empty volume, an empty database. The first start of a deployment has to create that data set, so the role starts the service with the setting off, and turns it on in the service as soon as the service is up (`om maintenant config update` of `app#0.environment`, then the rendered template and `/etc/maintenant.env`). Every later deployment reads it from the service and keeps it. It stays off in `ip-only`, where each node starts its own data set on its first failover.

Without an explicit root, checked on 2026-11-18 in `postgres/streaming`: with the service frozen, `MAINTENANT_STATE_DIR` removed from `app#0.environment` and `app#0` started alone, the start fails in 1.6 s and the instance turns `warn`:

```text
$ om maintenant instance start --rid app#0
WRN maintenant: app#0: stderr: maintenant exited before answering
ERR maintenant: app#0: start: /usr/bin/om exit code 1 not in success codes: [0]
INF maintenant: <<< done start [om maintenant instance start --rid app#0] in 1.625914977s, instance status is now warn, with warnings
$ journalctl -t maintenant -o cat
{"level":"ERROR","msg":"failed to initialize application","error":"MAINTENANT_REQUIRE_STATE_DIR is on but MAINTENANT_STATE_DIR is not set"}
$ om maintenant status
  avail                  warn
    app#0                X M2     / M2 ¹  forking
       mixed resource states: app#pg ip#0 up, app#0 down
```

The binary reads and verifies its licence before it checks the root, from the working directory om3 gives it (`cwd`, the state root itself), so nothing is written elsewhere: the trace of that start holds the state root only.

A deployment that changes the mode of an existing bench keeps the service, and so the requirement, while its new backend starts empty: `lab down` before `lab up` in another mode, or pass `-e maintenant_require_existing_data=false` once to let the new data set be created. Scenario 27 plays both refusals the cluster can meet: the volume left unmounted in `sqlite/drbd`, an empty database in `postgres/streaming`.

## No node identity in the service

Nothing tied to one node runs inside the service (FR-038): every node, the measurement machine included, is watched by an ordinary agent (`maintenant_agent`), enrolled once with its own identity under `/var/lib/maintenant-agent`, outside the service. The `maintenant` role refuses a deployment whose settings turn on `MAINTENANT_EMBEDDED_AGENT` or set `MAINTENANT_RUNTIME`, and a product account in the `docker` group of the node: the service would otherwise report as its own the agent or the containers of whichever node runs it, and a failover would swap them for another node's. The service then keeps no `embedded-agent` directory in its state root.

The product's API always lists one more host, `Local`, with an empty agent id: a live reading of the CPU, memory and disk of the machine that runs the server. It is not stored and has no identity to regenerate, but it is a different machine after each failover, and the binary offers no setting to leave it out. The hosts to trust are the agents: site-a, site-b and probe on the bench.

Checked on 2026-11-18 in `postgres/streaming`: the running service carries neither setting, the `maintenant` account is in no other group, the state root holds `.maintenant-license`, `shm` and `tmp` and no `embedded-agent`, and `/api/v1/agents` lists site-a, site-b and probe. Of the tables keyed by agent, only `heartbeats` holds a row under the local sentinel: `lab-writes`, the heartbeat the writes probe pings, which the API creates and which belongs to the deployment, not to a node.

## Falling back to OpenSVC 2.1

When om3 has to be given up (the criteria are in [`plan.md`](../../specs/030-ha-opensvc/plan.md), "Critères de repli vers 2.1"), `ansible/fallback-21.yml` reinstalls the cluster on OpenSVC 2.1. A cluster that mixes 2.1 and om3 does not work, so this is a full reinstall of both nodes and of the third machine, never a move node by node. The product, PostgreSQL, DRBD and their data are left as they are.

```sh
cd deploy/ha/ansible
ansible-playbook -i inventories/lab/hosts.yml fallback-21.yml -e ha_mode=postgres/streaming
```

In production, use `inventories/prod/hosts.yml` and the mode deployed. The role `opensvc_fallback_21` does this, on every machine unless stated:

1. Removes om3. It stops the service through om3 (`om maintenant stop --wait`, on the forming node), stops `maintenant-cluster-alert.timer` and `opensvc-arbitrator`, purges `opensvc-server`, `opensvc-client` and `opensvc-webapp`, and deletes the om3 apt repository, its key and its pin, `/etc/opensvc`, `/var/lib/opensvc`, `/var/log/opensvc` and `/var/tmp/opensvc`. om3 mounts a tmpfs on `/var/lib/opensvc/certs`; it is unmounted lazily first. 2.1 uses the same paths, so they are only deleted while the 2.1 package is absent, and a second run leaves 2.1 alone.
2. Installs the `opensvc` package of 2.1, pinned in `versions.yml` by version and sha256. 2.1 has no apt suite: the package is a plain architecture-independent `.deb` on repo.opensvc.com, held with dpkg once installed. The unit is `opensvc-agent`. On the third machine the agent stays a single-node cluster.
3. On the cluster nodes, names the cluster and declares the unicast heartbeat `hb#1` on the forming node, then joins the other node to it with `om daemon join --secret <cluster.secret> --node <forming node>`. 2.1 offers no other way to pass the secret: it is on the joining node's command line while the command runs.
4. Sets `cluster.quorum=true`, the arbitrator `arbitrator#1` and the relay heartbeat `hb#2`, both on the 2.1 agent of the third machine and authenticated by that agent's `cluster.secret`, and `node.split_action=reboot`, all in `cluster.conf`. When these settings change, it restarts the agent of the other node once they have reached it: 2.1 does not reload a cluster configuration copied from a peer whose date is older than its own last reload, and the node would go on without the arbitrator and the relay. It then waits until each node reports the arbitrator up and hears its peer through the relay.
5. Plays the `fencing` role with the 2.1 forms: the keyword is `stonith#<node>.cmd` instead of `stonith#<node>.command`, read and written with `om node get` and `om node set`. The callout and its check are the same.
6. Renders the mode's template, creates the service with `om maintenant create --config`, fails unless `om maintenant validate config` passes, starts it with `om maintenant start --wait`, then waits until it is up on exactly one node and `/api/v1/health` answers on the service address. The `app#0` environment comes from `/etc/maintenant.env` on the nodes: the fallback needs no licence key and no build on the controller, and a deployment that required its data set keeps requiring it. Rendering again later replaces the configuration but restarts nothing.

The service templates are written for both generations. The address uses `ipname` and `ipdev@<node>`, which om3 accepts as aliases of `name` and `dev`, and every other keyword they use exists under the same name in both. On 2.1-2076, `om <path> validate config` accepts the three templates as they are, with no warning.

Measured on the bench on 2026-11-18 in `postgres/streaming`: `om maintenant switch` from site-a to site-b left `/api/v1/health` unanswered for 8.1 s and returned after 13.5 s; site-b was promoted, site-a rewound and back as the synchronous standby. The switch back took 8.6 s and 13.4 s. In `ip-only`, 7.3 s and 10.4 s.

What the 2.1 deployment does not carry over:

- **The selective vote.** A 2.1 arbitrator has to be a 2.1 agent, and any node that reaches it gets the vote. An inter-site partition with the relay down therefore gives quorum to both nodes, as in setup 2 of the table above. In `sqlite/drbd` the `Outdated` refusal of `maintenant-fence` still keeps the passive node from shooting the only copy; in `postgres/streaming` and `ip-only` nothing does.
- **The cluster alerts.** The hooks and the script read om3's events and JSON. The role stops the timer, and nothing tells the operator that the arbitrator, a heartbeat or a peer is gone.
- **The relay's TLS and its user.** The relay and the arbitrator are reached on the third machine's 2.1 listener, port 1214, with messages encrypted by its secret. The relay heartbeat keeps 2.1's interval and timeout (5 s and 15 s) instead of the 3 s interval of the om3 deployment.
- **The bench tooling.** `lab status`, `run-all` and the scenarios read om3's commands and JSON: on 2.1 the bench reads `degraded`, and the full replay a fallback calls for needs them ported first.
- The service status reads `warn` on 2.1 because of its implicit `sync#i0`, which copies the configuration with rsync over SSH between the nodes, something this deployment does not set up. The daemon replicates the configuration without it.

No role goes back from 2.1 to om3. On the bench, `lab down` then `lab up` rebuilds everything. Elsewhere, release the hold on the `opensvc` package, purge it, delete `/etc/opensvc` and `/var/lib/opensvc` before playing `site-prod.yml`.

## Vocabulary

- **Measurement machine**: the fourth VM of the bench, outside both sites.
- **Probe**: one of the two measurement processes that machine runs (availability, writes). A probe is never the machine.
