#!/usr/bin/env bats

LAB="$BATS_TEST_DIRNAME/../lab"
SCENARIOS="$BATS_TEST_DIRNAME/../scenarios"
WRITES='{"ack": 100, "refused": 0, "unknown": 0, "lost": 2, "lost_seqs": [7, 9], "unrecorded": 0, "unknown_present": 0, "unknown_absent": 0}'

# lab_fn <edition> <shell code>: runs the code with the functions of lab loaded and the service on <edition>.
lab_fn() {
	LAB_SOURCED=1 sh -c '. "$0"; RUN_EDITION=$1; eval "$2"' "$LAB" "$1" "$2"
}

@test "a scenario that requires Pro is skipped below Pro, and stays not applicable where it has no object" {
	run lab_fn community "run_all_scenario 27 $SCENARIOS/27-empty-data-set.yml sqlite/drbd '' $BATS_TEST_TMPDIR/log $BATS_TEST_TMPDIR/27.ndjson"
	[ "$status" -eq 0 ]
	jq -e '.verdict == "skipped" and .reason == "Pro licence, the service runs community" and .repetitions == 0' "$BATS_TEST_TMPDIR/27.ndjson"
	run lab_fn community "run_all_scenario 27 $SCENARIOS/27-empty-data-set.yml ip-only '' $BATS_TEST_TMPDIR/log $BATS_TEST_TMPDIR/27-ip.ndjson"
	jq -e '.verdict == "not_applicable"' "$BATS_TEST_TMPDIR/27-ip.ndjson"
}

@test "below Pro, the writes of sqlite/drbd are reported but do not decide the verdict" {
	run lab_fn community "measure_reasons '[\"writes\"]' sqlite/drbd '$WRITES' null null null null null null null"
	[ "$status" -eq 0 ]
	[ "$output" = "[]" ]
	run lab_fn pro "measure_reasons '[\"writes\"]' sqlite/drbd '$WRITES' null null null null null null null"
	[ "$(jq -r '.[0]' <<<"$output")" = "writes: 2 acknowledged writes lost (seq 7, 9)" ]
	run lab_fn community "measure_reasons '[\"writes\"]' postgres/streaming '$WRITES' null null null null null null null"
	[ "$(jq 'length' <<<"$output")" -eq 1 ]
	run lab_fn community "build_scenario_summary 2 loss 1 '[{\"writes\": $WRITES, \"verdict\": \"pass\"}]' '[\"writes\"]' sqlite/drbd"
	[ "$(jq -c '.measures.writes | {lost, verdict}' <<<"$output")" = '{"lost":2,"verdict":"skipped (Pro licence)"}' ]
	run lab_fn pro "build_scenario_summary 2 loss 1 '[{\"writes\": $WRITES, \"verdict\": \"pass\"}]' '[\"writes\"]' sqlite/drbd"
	[ "$(jq -c '.measures.writes | has("verdict")' <<<"$output")" = false ]
}

@test "the reported synchronous setting is the one the binary applies" {
	run lab_fn pro 'effective_synchronous FULL "$RUN_EDITION"'
	[ "$output" = FULL ]
	run lab_fn personal 'effective_synchronous FULL "$RUN_EDITION"'
	[ "$output" = NORMAL ]
	run lab_fn personal 'effective_synchronous NORMAL "$RUN_EDITION"'
	[ "$output" = NORMAL ]
	run lab_fn personal 'effective_synchronous "" "$RUN_EDITION"'
	[ "$output" = "" ]
}
