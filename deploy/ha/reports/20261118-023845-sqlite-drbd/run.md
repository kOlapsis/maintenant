# HA bench run 20261118-023845-sqlite-drbd

Mode: sqlite/drbd

## Versions

- maintenant: v1.11.0-72-g173bae54-dirty
- edition: pro
- opensvc: om version v3.0.0-rc62-0-ge29c763a7
- drbd: 9.2.20
- postgres: n/a
- kernel: 6.1.0-56-cloud-amd64
- lab_commit: 173bae54

## Settings

- sqlite_synchronous: FULL
- hb_timeout_s: n/a
- ready_period_s: n/a
- quorum: yes
- stonith: yes
- sync_standby: n/a

## Inventory

inventory: pass

- written on site-a: /var/lib/maintenant, /var/lib/maintenant/.maintenant-license, /var/lib/maintenant/.maintenant-write-probe-1649687795, /var/lib/maintenant/.maintenant-write-probe-1887256356, /var/lib/maintenant/.maintenant-write-probe-1954474250, /var/lib/maintenant/maintenant.db, /var/lib/maintenant/maintenant.db-shm, /var/lib/maintenant/maintenant.db-wal, /var/lib/maintenant/shm, /var/lib/maintenant/shm/.maintenant-write-probe
- written on site-b: /var/lib/maintenant, /var/lib/maintenant/.maintenant-license, /var/lib/maintenant/.maintenant-write-probe-531666313, /var/lib/maintenant/maintenant.db, /var/lib/maintenant/maintenant.db-journal, /var/lib/maintenant/maintenant.db-shm, /var/lib/maintenant/maintenant.db-wal, /var/lib/maintenant/shm, /var/lib/maintenant/shm/.maintenant-write-probe

## Scenarios

| # | Scenario | Verdict | Repetitions | RTO min/p50/max | Writes lost/acked | Telemetry gap | Samples lost | Alerts induced | Agents back/expected | Not measured |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | Clean switchover | pass | 1 | 5.499s / 5.499s / 5.499s | 0/28 | 9.000070673s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 1.999310527s | - |
| 2 | Abrupt loss of the active node | pass | 1 | 25.3s / 25.3s / 25.3s | 0/74 | 31.000884903s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 4.999999404s | - |
| 3 | Kernel panic | pass | 1 | 28.1s / 28.1s / 28.1s | 0/76 | 36.00004002s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 5.000033724s | - |
| 4 | Freeze of the cluster agent, without a crash | pass | 1 | 0s / 0s / 0s | 0/72 | 1.000171907s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 5 | Inter-site partition | pass | 1 | 0s / 0s / 0s | 0/71 | 1.000794811s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 40.999900421s | - |
| 6 | Loss of the service address | pass | 1 | 5.5s / 5.5s / 5.5s | 0/19 | 7.00080128s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 7 | Application crash | pass | 1 | 10.499s / 10.499s / 10.499s | 0/73 | 14.999994537s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 19.999972972s | - |
| 8 | Application freeze | pass | 1 | 27.199s / 27.199s / 27.199s | 0/72 | 28.98765661s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0.999982109s | - |
| 9 | Full volume | pass | 1 | 0s / 0s / 0s | 0/41 | 1.000091211s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 10 | Loss of the PostgreSQL primary | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 11 | Degraded WAN | pass | 1 | 0s / 0s / 0s | 0/106 | 3.161887849s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 12 | Forced split-brain | pass | 1 | 7.199s / 7.199s / 7.199s | 0/81 | 12.999965274000001s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 2.9999967339999998s | - |
| 15 | Standby absent while writes continue | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 16 | Former primary returns and is rebuilt as standby | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 17 | Write-ahead log retention exhausted | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 18 | Forced promotion | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 19 | Full giveback to the preferred node | pass | 1 | 5.4s / 5.4s / 5.4s | 0/73 | 8.000051524s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 2.000013008s | - |
| 20 | SQLite journal recovery after crash | pass | 1 | 28.299s / 28.299s / 28.299s | 0/74 | 33.99997512s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 6.000022529s | - |
| 21 | Volume resynchronisation when the node returns | pass | 1 | 24.999s / 24.999s / 24.999s | 0/82 | 29.697557174s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 4.991836467s | - |
| 22 | Storage split-brain and its manual resolution | pass | 1 | 0s / 0s / 0s | 0/12 | 1.000551518s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 23 | Freeze of the active node | pass | 1 | 25.4s / 25.4s / 25.4s | 0/73 | 28.767333123s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 4.999991032s | - |
| 24 | Relay down, then inter-site partition | pass | 1 | 0s / 0s / 0s | 0/73 | 1.000863368s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 0s | - |
| 25 | Third site unreachable | pass | 1 | 0s / 0s / 0s | 0/102 | 1.000880303s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 26 | Storage unreachable while the process lives | pass | 1 | 0s / 0s / 0s | 0/71 | 78.999978464s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 95.999102348s | - |
| 27 | The service refuses a missing or empty data set | pass | 1 | 3.299s / 3.299s / 3.299s | 0/70 | 6.999998833s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 4.000076897s | - |

## Cluster measures

| # | Scenario | Measures |
|---|---|---|
| 1 | Clean switchover | identities: unchanged 1/1 |
| 2 | Abrupt loss of the active node | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by resync, max 1.036s, primary before rebuild 0/1; nodes_written: 1; inventory: pass 1/1; identities: unchanged 1/1 |
| 3 | Kernel panic | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by resync, max 1.425s, primary before rebuild 0/1; nodes_written: 1; inventory: pass 1/1; identities: unchanged 1/1 |
| 4 | Freeze of the cluster agent, without a crash | failover_count: 0; agent_watchdog_restart: 1; nodes_written: 1 |
| 5 | Inter-site partition | failover_count: 0; nodes_written: 1; divergence: 0 |
| 7 | Application crash | local_restarts: app 1 of limit 2, failover in 0/1 (expected: no) |
| 8 | Application freeze | detection_delay_s: 12.051s |
| 9 | Full volume | failover_count: 0; inventory: pass 1/1 |
| 11 | Degraded WAN | failover_count: 0 |
| 12 | Forced split-brain | crash_confirmed: confirmed 1/1, crashed site-b, started before crash none; nodes_written: 1; divergence: 0 |
| 19 | Full giveback to the preferred node | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by none, max n/as, primary before rebuild 0/1; identities: unchanged 1/1 |
| 20 | SQLite journal recovery after crash | identities: unchanged 1/1 |
| 21 | Volume resynchronisation when the node returns | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by resync, max 0.533s, primary before rebuild 0/1; nodes_written: 1; identities: unchanged 1/1 |
| 23 | Freeze of the active node | fencing_outcome: fenced site-a (injected node in 1/1), failed none, started elsewhere before the fence 0/1; primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by resync, max 0.74s, primary before rebuild 0/1; nodes_written: 1; identities: unchanged 1/1 |
| 24 | Relay down, then inter-site partition | nodes_written: 1; divergence: 0 |
| 25 | Third site unreachable | failover_count: 0; nodes_written: 1 |
| 26 | Storage unreachable while the process lives | failover_count: 0 |
| 27 | The service refuses a missing or empty data set | failover_count: 0; inventory: pass 1/1 |

## Not applicable

- 10 Loss of the PostgreSQL primary: there is no external database in this mode
- 15 Standby absent while writes continue: no PostgreSQL standby in this mode
- 16 Former primary returns and is rebuilt as standby: no PostgreSQL standby in this mode; the returning node's resynchronisation is scenario 21
- 17 Write-ahead log retention exhausted: no write-ahead log shipping in this mode
- 18 Forced promotion: there is no external database in this mode

## Totals

- scenarios: 25
- pass: 20
- fail: 0
- not_applicable: 5
