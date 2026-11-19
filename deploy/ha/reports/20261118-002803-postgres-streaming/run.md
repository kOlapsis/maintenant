# HA bench run 20261118-002803-postgres-streaming

Mode: postgres/streaming

## Versions

- maintenant: v1.11.0-72-g173bae54-dirty
- edition: pro
- opensvc: om version v3.0.0-rc62-0-ge29c763a7
- drbd: n/a
- postgres: 16.15-1.pgdg12+2
- kernel: 6.1.0-53-cloud-amd64
- lab_commit: 173bae54

## Settings

- sqlite_synchronous: NORMAL
- hb_timeout_s: n/a
- ready_period_s: n/a
- quorum: yes
- stonith: yes
- sync_standby: block

## Inventory

inventory: pass

- written on site-a: /var/lib/maintenant, /var/lib/maintenant/.maintenant-license, /var/lib/maintenant/.maintenant-write-probe-2324997864, /var/lib/maintenant/.maintenant-write-probe-3145389422, /var/lib/maintenant/.maintenant-write-probe-3267295236, /var/lib/maintenant/.maintenant-write-probe-3564892849, /var/lib/maintenant/.maintenant-write-probe-36709582, /var/lib/maintenant/shm, /var/lib/maintenant/shm/.maintenant-write-probe
- written on site-b: /var/lib/maintenant, /var/lib/maintenant/.maintenant-license, /var/lib/maintenant/.maintenant-write-probe-1139293805, /var/lib/maintenant/.maintenant-write-probe-200370999, /var/lib/maintenant/.maintenant-write-probe-3260351080, /var/lib/maintenant/.maintenant-write-probe-3469995353, /var/lib/maintenant/.maintenant-write-probe-3956422050, /var/lib/maintenant/shm, /var/lib/maintenant/shm/.maintenant-write-probe

## Scenarios

| # | Scenario | Verdict | Repetitions | RTO min/p50/max | Writes lost/acked | Telemetry gap | Samples lost | Alerts induced | Agents back/expected | Not measured |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | Clean switchover | pass | 1 | 7.2s / 7.2s / 7.2s | 0/21 | 9.000061479s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 1.9999880540000001s | - |
| 2 | Abrupt loss of the active node | pass | 1 | 30.1s / 30.1s / 30.1s | 0/71 | 35.000020444s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 5.000020982s | - |
| 3 | Kernel panic | pass | 1 | 32.099s / 32.099s / 32.099s | 0/72 | 34.999987449s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 3.999941195s | - |
| 4 | Freeze of the cluster agent, without a crash | pass | 1 | 0s / 0s / 0s | 0/71 | 1.000094327s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 5 | Inter-site partition | pass | 1 | 0s / 0s / 0s | 0/20 | 28.999998974s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 68.999915137s | - |
| 6 | Loss of the service address | pass | 1 | 6.8s / 6.8s / 6.8s | 0/19 | 9.001778616s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 7 | Application crash | pass | 1 | 1.199s / 1.199s / 1.199s | 0/71 | 3.000014735s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 1.999985734s | - |
| 8 | Application freeze | pass | 1 | 27.899s / 27.899s / 27.899s | 0/73 | 29.000046222s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 9 | Full volume | pass | 1 | 0s / 0s / 0s | 0/42 | 1.000114614s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 10 | Loss of the PostgreSQL primary | pass | 1 | 0s / 0s / 0s | 0/25 | 8.792901145s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 11 | Degraded WAN | pass | 1 | 0s / 0s / 0s | 0/134 | 1.3541690929999999s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 12 | Forced split-brain | pass | 1 | 13.399s / 13.399s / 13.399s | 0/76 | 15.999982071s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 4.999951059s | - |
| 15 | Standby absent while writes continue | pass | 1 | 0s / 0s / 0s | 0/27 | 1.000414412s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 1.000046361s | - |
| 16 | Former primary returns and is rebuilt as standby | pass | 1 | 28.6s / 28.6s / 28.6s | 0/81 | 30.999948309s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 4.9999028039999995s | - |
| 17 | Write-ahead log retention exhausted | pass | 1 | 0s / 0s / 0s | 0/13 | 1.000092793s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 18 | Forced promotion | pass | 1 | 10.699s / 10.699s / 10.699s | 0/73 | 29.999959425s | 1 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 4.999986599s | - |
| 19 | Full giveback to the preferred node | pass | 1 | 5.7s / 5.7s / 5.7s | 0/74 | 10.000024401s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 2.999963407s | - |
| 20 | SQLite journal recovery after crash | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 21 | Volume resynchronisation when the node returns | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 22 | Storage split-brain and its manual resolution | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 23 | Freeze of the active node | pass | 1 | 31.099s / 31.099s / 31.099s | 0/76 | 32.000076067s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 3.999877064s | - |
| 24 | Relay down, then inter-site partition | pass | 1 | 0s / 0s / 0s | 0/42 | 20.000017949s | 0 | agent=0 hb=0 endpoint=0 other=0 | 2/2, max 30.999972325s | - |
| 25 | Third site unreachable | pass | 1 | 0s / 0s / 0s | 0/102 | 1.00008903s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 26 | Storage unreachable while the process lives | pass | 1 | 2.999s / 2.999s / 2.999s | 0/130 | 21.999916963s | 2 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 0s | - |
| 27 | The service refuses a missing or empty data set | pass | 1 | 3.8s / 3.8s / 3.8s | 0/69 | 8.99997783s | 0 | agent=0 hb=0 endpoint=0 other=0 | 3/3, max 3.9999944320000003s | - |

## Cluster measures

| # | Scenario | Measures |
|---|---|---|
| 1 | Clean switchover | identities: unchanged 1/1 |
| 2 | Abrupt loss of the active node | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by rewind, max 3.459s, primary before rebuild 0/1; nodes_written: 1; inventory: pass 1/1; identities: unchanged 1/1 |
| 3 | Kernel panic | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by rewind, max 3.986s, primary before rebuild 0/1; nodes_written: 1; inventory: pass 1/1; identities: unchanged 1/1 |
| 4 | Freeze of the cluster agent, without a crash | failover_count: 0; agent_watchdog_restart: 1; nodes_written: 1 |
| 5 | Inter-site partition | failover_count: 0; nodes_written: 1; divergence: 0 |
| 7 | Application crash | local_restarts: app 1 of limit 2, failover in 0/1 (expected: no) |
| 8 | Application freeze | detection_delay_s: 12.534s |
| 9 | Full volume | failover_count: 0; inventory: pass 1/1 |
| 10 | Loss of the PostgreSQL primary | local_restarts: postgres 1 of limit 2, failover in 0/1 (expected: no); primary_count: 1, two_primaries 0 |
| 11 | Degraded WAN | failover_count: 0 |
| 12 | Forced split-brain | crash_confirmed: confirmed 1/1, crashed site-a, started before crash none; nodes_written: 1; divergence: 0 |
| 15 | Standby absent while writes continue | sync_standby: block; loss_window: opened 0/1 |
| 16 | Former primary returns and is rebuilt as standby | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by rewind, max 4.171s, primary before rebuild 0/1; identities: unchanged 1/1 |
| 17 | Write-ahead log retention exhausted | former_primary_rebuild: rebuilt 1/1 by basebackup, max 2.772s, primary before rebuild 0/1 |
| 18 | Forced promotion | local_restarts: postgres 2 of limit 2, failover in 1/1 (expected: yes); primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by rewind, max 3.312s, primary before rebuild 0/1; identities: unchanged 1/1 |
| 19 | Full giveback to the preferred node | primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by rewind, max 2.267s, primary before rebuild 0/1; identities: unchanged 1/1 |
| 23 | Freeze of the active node | fencing_outcome: fenced site-a (injected node in 1/1), failed none, started elsewhere before the fence 0/1; primary_count: 1, two_primaries 0; former_primary_rebuild: rebuilt 1/1 by rewind, max 3.628s, primary before rebuild 0/1; nodes_written: 1; identities: unchanged 1/1 |
| 24 | Relay down, then inter-site partition | nodes_written: 1; divergence: 0 |
| 25 | Third site unreachable | failover_count: 0; nodes_written: 1 |
| 26 | Storage unreachable while the process lives | failover_count: 0 |
| 27 | The service refuses a missing or empty data set | failover_count: 0; inventory: pass 1/1 |

## Not applicable

- 20 SQLite journal recovery after crash: no SQLite database in this mode
- 21 Volume resynchronisation when the node returns: no replicated volume in this mode; the returning node is rebuilt as a standby in scenario 16
- 22 Storage split-brain and its manual resolution: no replicated volume in this mode; a PostgreSQL split brain is scenario 12

## Totals

- scenarios: 25
- pass: 22
- fail: 0
- not_applicable: 3
