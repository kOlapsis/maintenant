# HA bench run 20261026-130924-ip-only

Mode: ip-only

## Versions

- maintenant: v1.11.0-57-g5e0e462-dirty
- edition: pro
- opensvc: om version v3.0.0-rc53-0-gad6b92313
- drbd: n/a
- postgres: n/a
- kernel: 6.1.0-53-cloud-amd64
- lab_commit: 5e0e462

## Settings

- sqlite_synchronous: NORMAL
- hb_timeout_s: n/a
- ready_period_s: n/a
- quorum: yes
- stonith: yes
- sync_standby: n/a

## Scenarios

| # | Scenario | Verdict | Repetitions | RTO min/p50/max | Writes lost/acked | Telemetry gap | Samples lost | Alerts induced | Agents back/expected | Not measured |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | Clean switchover | pass | 1 | 7.499s / 7.499s / 7.499s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 2 | Abrupt loss of the active node | pass | 20 | 22.497s / 24.35s / 26s | not applicable | not applicable | not applicable | not applicable | not applicable | inventory |
| 3 | Kernel panic | pass | 20 | 21.299s / 23.1495s / 26.8s | not applicable | not applicable | not applicable | not applicable | not applicable | inventory |
| 4 | Freeze of the cluster agent, without a crash | pass | 1 | 0s / 0s / 0s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 5 | Inter-site partition | pass | 1 | 4.799s / 4.799s / 4.799s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 6 | Loss of the service address | pass | 10 | 2.9s / 3.599s / 4.599s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 7 | Application crash | pass | 1 | 1.399s / 1.399s / 1.399s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 8 | Application freeze | pass | 1 | 29.6s / 29.6s / 29.6s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 9 | Full volume | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 10 | Loss of the PostgreSQL primary | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 11 | Degraded WAN | pass | 1 | 0s / 0s / 0s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 12 | Forced split-brain | pass | 1 | 5.899s / 5.899s / 5.899s | not applicable | not applicable | not applicable | not applicable | not applicable | - |
| 15 | Standby absent while writes continue | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 16 | Former primary returns and is rebuilt as standby | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 17 | Write-ahead log retention exhausted | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 18 | Forced promotion | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 19 | Full giveback to the preferred node | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 20 | SQLite journal recovery after crash | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 21 | Volume resynchronisation when the node returns | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 22 | Storage split-brain and its manual resolution | not_applicable | 0 | n/a | n/a | n/a | n/a | n/a | n/a | - |
| 23 | Freeze of the active node | pass | 1 | 23.6s / 23.6s / 23.6s | not applicable | not applicable | not applicable | not applicable | not applicable | - |

## Cluster measures

| # | Scenario | Measures |
|---|---|---|
| 2 | Abrupt loss of the active node | primary_count: not applicable; former_primary_rebuild: not applicable; nodes_written: 1 |
| 3 | Kernel panic | primary_count: not applicable; former_primary_rebuild: not applicable; nodes_written: 1 |
| 4 | Freeze of the cluster agent, without a crash | failover_count: 0; agent_watchdog_restart: 1; nodes_written: 1 |
| 5 | Inter-site partition | nodes_written: 1; divergence: not applicable |
| 7 | Application crash | local_restarts: app 1 of limit 2, failover in 0/1 (expected: no) |
| 8 | Application freeze | detection_delay_s: 14.322s |
| 11 | Degraded WAN | failover_count: 0 |
| 12 | Forced split-brain | crash_confirmed: confirmed 1/1, crashed site-a, started before crash none; nodes_written: 1; divergence: not applicable |
| 23 | Freeze of the active node | fencing_outcome: fenced site-b (injected node in 1/1), failed none, started elsewhere before the fence 0/1; primary_count: not applicable; former_primary_rebuild: not applicable; nodes_written: 1 |

## Not applicable

- 9 Full volume: no service volume in this mode
- 10 Loss of the PostgreSQL primary: no PostgreSQL in this mode
- 15 Standby absent while writes continue: no PostgreSQL in this mode
- 16 Former primary returns and is rebuilt as standby: no PostgreSQL in this mode
- 17 Write-ahead log retention exhausted: no PostgreSQL in this mode
- 18 Forced promotion: no PostgreSQL in this mode
- 19 Full giveback to the preferred node: no replicated copy to compare in this mode; scenario 1 covers the move itself
- 20 SQLite journal recovery after crash: the database is local to each node in this mode, nothing is recovered on the other one
- 21 Volume resynchronisation when the node returns: no replicated volume in this mode
- 22 Storage split-brain and its manual resolution: no replicated volume in this mode

## Totals

- scenarios: 21
- pass: 11
- fail: 0
- not_applicable: 10
