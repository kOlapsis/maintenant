#!/usr/bin/env bats

LAB="$BATS_TEST_DIRNAME/../lab"
AGENT_MEASURES='["agents","telemetry_gap_s","telemetry_samples_lost"]'

# lab_fn <state dir> <shell code>: runs shell code with the functions of lab loaded and the bench state in <state dir>.
lab_fn() {
	LAB_SOURCED=1 sh -c '. "$0"; STATE_DIR=$1; eval "$2"' "$LAB" "$1" "$2"
}

@test "up accepts --no-licence before and after --mode" {
	run "$LAB" up --no-licence --mode nonsense
	[ "$status" -eq 2 ]
	[[ "$output" == *"unknown mode: nonsense"* ]]

	run "$LAB" up --mode nonsense --no-licence
	[ "$status" -eq 2 ]
	[[ "$output" == *"unknown mode: nonsense"* ]]

	run "$LAB" up --no-licence --nonsense
	[ "$status" -eq 2 ]
	[[ "$output" == *"unknown option for up: --nonsense"* ]]
}

@test "the bench runs with a licence until its state directory says otherwise" {
	run lab_fn "$BATS_TEST_TMPDIR" 'without_licence'
	[ "$status" -ne 0 ]

	: >"$BATS_TEST_TMPDIR/no-licence"
	run lab_fn "$BATS_TEST_TMPDIR" 'without_licence'
	[ "$status" -eq 0 ]

	rm "$BATS_TEST_TMPDIR/no-licence"
	run lab_fn "$BATS_TEST_TMPDIR" 'without_licence'
	[ "$status" -ne 0 ]
}

@test "without a licence the measures that need agents are not applicable, in every mode" {
	for mode in ip-only postgres/streaming sqlite/drbd; do
		run lab_fn "$BATS_TEST_TMPDIR" "not_applicable_measures $mode | jq -c 'index(\"agents\")'"
		if [ "$mode" = ip-only ]; then
			[ "$output" != null ]
		else
			[ "$output" = null ]
		fi

		: >"$BATS_TEST_TMPDIR/no-licence"
		run lab_fn "$BATS_TEST_TMPDIR" "not_applicable_measures $mode | jq -c --argjson a '$AGENT_MEASURES' 'all(\$a[]; . as \$m | index(\$m) != null)'"
		rm "$BATS_TEST_TMPDIR/no-licence"
		[ "$status" -eq 0 ]
		[ "$output" = true ]
	done
}

@test "without a licence alerts_induced, writes and identities stay applicable" {
	: >"$BATS_TEST_TMPDIR/no-licence"
	run lab_fn "$BATS_TEST_TMPDIR" 'not_applicable_measures sqlite/drbd'
	[ "$status" -eq 0 ]
	echo "$output" | jq -e 'index("alerts_induced") == null and index("writes") == null and index("identities") == null'
}

# reasons <state dir>: the failures measure_reasons finds when the observer measured the alerts and nothing else.
reasons() {
	lab_fn "$1" 'measure_reasons "[\"alerts_induced\",\"telemetry_gap_s\",\"telemetry_samples_lost\",\"agents\"]" sqlite/drbd null null \
		"{\"alerts_induced\":{\"agent_offline\":0,\"heartbeat_overdue\":0,\"endpoint_down\":0,\"other\":0},\"alerts_induced_ids\":[],\"telemetry_gap_s\":null,\"telemetry_samples_lost\":null,\"agents\":null,\"errors\":{}}" \
		null null null null null'
}

@test "a licensed run fails a repetition for the agent measures the observer left empty" {
	run reasons "$BATS_TEST_TMPDIR"
	[ "$status" -eq 0 ]
	echo "$output" | jq -e 'map(select(startswith("telemetry_gap_s:") or startswith("telemetry_samples_lost:") or startswith("agents:"))) | length == 3'
}

@test "an unlicensed run does not fail a repetition for them" {
	: >"$BATS_TEST_TMPDIR/no-licence"
	run reasons "$BATS_TEST_TMPDIR"
	[ "$status" -eq 0 ]
	[ "$output" = "[]" ]
}

@test "the scenario summary reports the agent measures not applicable without a licence" {
	: >"$BATS_TEST_TMPDIR/no-licence"
	run lab_fn "$BATS_TEST_TMPDIR" 'build_scenario_summary 2 loss 1 "[{\"verdict\":\"pass\",\"rto_ms\":1000}]" "[\"agents\",\"telemetry_gap_s\"]" sqlite/drbd'
	[ "$status" -eq 0 ]
	echo "$output" | jq -e '.verdict == "pass" and all(.measures.agents, .measures.telemetry_gap_s, .measures.telemetry_samples_lost; . == "not_applicable") and (.not_measured | length == 0)'
}

# run_json <licence setting or empty> <name>: a minimal run, with the licence setting when there is one.
run_json() {
	mkdir -p "$BATS_TEST_TMPDIR/$2"
	jq -n --arg id "$2" --arg licence "$1" '{
		run_id: $id,
		mode: {backend: "sqlite", replication: "drbd"},
		versions: {maintenant: "dev"},
		settings: ({quorum: true} + (if $licence == "" then {} else {licence: $licence} end)),
		inventory: null,
		scenarios: [{id: 2, name: "loss", verdict: "pass", repetitions: 1, measures_declared: ["agents"],
			measures: {rto_ms: {min: 1, p50: 1, max: 1}, agents: "not_applicable", telemetry_gap_s: "not_applicable", telemetry_samples_lost: "not_applicable"}}],
		totals: {scenarios: 1, pass: 1, fail: 0, not_applicable: 0}
	}' >"$BATS_TEST_TMPDIR/$2/run.json"
}

@test "the report of an unlicensed run names the licence and the reason" {
	run_json none unlicensed
	run lab_fn "$BATS_TEST_TMPDIR" "render_report $BATS_TEST_TMPDIR/unlicensed/run.json"
	[ "$status" -eq 0 ]
	[[ "$output" == *"- licence: none"* ]]
	[[ "$output" == *"- telemetry_gap_s, telemetry_samples_lost, agents: no licence, the bench runs in embedded mode without agents"* ]]
	[[ "$output" == *"| not applicable | not applicable | - | not applicable |"* ]]
}

@test "the report of a licensed run says nothing of it" {
	run_json "" licensed
	run lab_fn "$BATS_TEST_TMPDIR" "render_report $BATS_TEST_TMPDIR/licensed/run.json"
	[ "$status" -eq 0 ]
	[[ "$output" != *"licence"* ]]
}

@test "comparing a licensed run with an unlicensed one reports a setting that differs" {
	run_json "" licensed
	run_json none unlicensed
	run "$LAB" report --compare "$BATS_TEST_TMPDIR/licensed" "$BATS_TEST_TMPDIR/unlicensed"
	[ "$status" -eq 1 ]
	[[ "$output" == *'- differs, licence: null / "none"'* ]]
	[[ "$output" == *"- comparable: no"* ]]
}

@test "a complete unlicensed run does not remove the report of the licensed run of its mode" {
	for id in 20261101-100000-sqlite-drbd 20261102-100000-sqlite-drbd-no-licence 20261103-100000-sqlite-drbd-no-licence; do
		mkdir -p "$BATS_TEST_TMPDIR/reports/$id"
	done
	run env LAB_SOURCED=1 sh -c '. "$0"; HA_DIR=$1; prune_reports 20261103-100000-sqlite-drbd-no-licence' "$LAB" "$BATS_TEST_TMPDIR"
	[ "$status" -eq 0 ]
	[ "$(ls "$BATS_TEST_TMPDIR/reports" | paste -sd' ' -)" = "20261101-100000-sqlite-drbd 20261103-100000-sqlite-drbd-no-licence" ]
}

@test "the observer leaves the remote agent measures out with -no-agents and still measures the alerts" {
	command -v go >/dev/null || skip "go is missing"
	(cd "$BATS_TEST_DIRNAME/../probes" && go build -o "$BATS_TEST_TMPDIR/observer" ./observer)
	printf '{"seq":1,"wall":"2027-01-15T10:00:00Z","reachable":true,"hosts":[{"agent_id":"00000000-0000-0000-0000-000000000000","is_local":true,"available":true}],"alerts":[]}\n' >"$BATS_TEST_TMPDIR/observer.ndjson"
	args="-mode summarise -journal $BATS_TEST_TMPDIR/observer.ndjson -from 2027-01-15T10:00:01Z -to 2027-01-15T10:00:11Z -base http://127.0.0.1:9"

	run sh -c "$BATS_TEST_TMPDIR/observer $args -container-name w 2>&1"
	[ "$status" -ne 0 ]
	[[ "$output" == *"telemetry_gap_s"* ]]

	run sh -c "$BATS_TEST_TMPDIR/observer $args -no-agents"
	[ "$status" -eq 0 ]
	echo "$output" | jq -e '.errors == {} and .telemetry_gap_s == null and .telemetry_samples_lost == null and .agents == null and .alerts_induced != null'
}
