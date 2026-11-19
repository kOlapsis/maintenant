#!/usr/bin/env bats

LAB="$BATS_TEST_DIRNAME/../lab"

# run_dir <name> <rto p50 ms> <verdict of scenario 3> <hb_timeout_s>: writes a minimal run under the test directory.
run_dir() {
	mkdir -p "$BATS_TEST_TMPDIR/$1"
	jq -n --arg id "$1" --argjson rto "$2" --arg v3 "$3" --argjson hb "$4" '{
		run_id: $id,
		mode: {backend: "sqlite", replication: "drbd"},
		versions: {maintenant: "dev", lab_commit: $id},
		settings: {hb_timeout_s: $hb, quorum: true},
		scenarios: [
			{id: 2, name: "loss", verdict: "pass", repetitions: 20,
			 measures: {rto_ms: {min: $rto, p50: $rto, max: $rto}, telemetry_gap_s: "not_measured", agents: {max_reconnect_s: 4}}},
			{id: 3, name: "panic", verdict: $v3, repetitions: 1, measures: null}
		]
	}' >"$BATS_TEST_TMPDIR/$1/run.json"
}

@test "two runs with the same verdicts and settings and close timings compare" {
	run_dir a 26000 pass 15
	run_dir b 34000 pass 15
	run "$LAB" report --compare "$BATS_TEST_TMPDIR/a" "$BATS_TEST_TMPDIR/b"
	[ "$status" -eq 0 ]
	[[ "$output" == *"- comparable: yes"* ]]
	[[ "$output" == *"- lab_commit: a / b"* ]]
}

@test "a timing outside the tolerance, a verdict or a setting that differs fails the comparison" {
	run_dir a 26000 pass 15
	run_dir slow 60000 pass 15
	run "$LAB" report --compare "$BATS_TEST_TMPDIR/a" "$BATS_TEST_TMPDIR/slow"
	[ "$status" -eq 1 ]
	[[ "$output" == *"| 2 | loss | pass | 20 / 20 | rto p50 26s / 60s; rto max 26s / 60s |"* ]]

	run_dir failed 26000 fail 15
	run "$LAB" report --compare "$BATS_TEST_TMPDIR/a" "$BATS_TEST_TMPDIR/failed"
	[ "$status" -eq 1 ]
	[[ "$output" == *"| 3 | panic | differs: pass / fail |"* ]]

	run_dir hb 26000 pass 20
	run "$LAB" report --compare "$BATS_TEST_TMPDIR/a" "$BATS_TEST_TMPDIR/hb"
	[ "$status" -eq 1 ]
	[[ "$output" == *"- differs, hb_timeout_s: 15 / 20"* ]]
}

@test "a complete run removes the earlier reports of its mode and only of its mode" {
	for id in 20261101-100000-sqlite-drbd 20261102-100000-sqlite-drbd 20261103-100000-sqlite-drbd 20261101-100000-postgres-streaming; do
		mkdir -p "$BATS_TEST_TMPDIR/reports/$id"
	done
	run env LAB_SOURCED=1 sh -c '. "$0"; HA_DIR=$1; prune_reports 20261102-100000-sqlite-drbd' "$LAB" "$BATS_TEST_TMPDIR"
	[ "$status" -eq 0 ]
	[ "$(ls "$BATS_TEST_TMPDIR/reports" | paste -sd' ' -)" = "20261101-100000-postgres-streaming 20261102-100000-sqlite-drbd" ]
}
