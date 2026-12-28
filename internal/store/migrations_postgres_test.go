// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMigratePostgres_FreshDatabase pins FR-014: an empty database gets the
// whole schema without any manual step, and a second run finds nothing to do.
func TestMigratePostgres_FreshDatabase(t *testing.T) {
	dsn := createTestDatabase(t, testAdminDSN(t))
	ctx := context.Background()
	logger := testLogger()

	db, err := OpenPostgres(ctx, dsn, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, Migrate(ctx, db, logger))

	head, err := EmbeddedHeadVersion(DialectPostgres)
	require.NoError(t, err)
	v, err := db.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, v, "fresh database must land on the embedded head")

	// The sentinel agent is installed by the baseline.
	var hostname string
	require.NoError(t, db.ReadDB().QueryRow(
		"SELECT hostname FROM agents WHERE id = '00000000-0000-0000-0000-000000000000'").Scan(&hostname))
	assert.Equal(t, "local", hostname)

	// Second run: no pending migrations, no error, same version.
	require.NoError(t, Migrate(ctx, db, logger))
	v2, err := db.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, v, v2)
}

// TestMigratePostgres_ConcurrentInstall pins FR-016: several instances
// starting together on an empty database stay correct, exactly one installs
// and the others wait on the migration lock and find nothing to do.
func TestMigratePostgres_ConcurrentInstall(t *testing.T) {
	dsn := createTestDatabase(t, testAdminDSN(t))
	ctx := context.Background()
	logger := testLogger()

	const n = 4
	dbs := make([]*DB, n)
	for i := range dbs {
		db, err := OpenPostgres(ctx, dsn, logger)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		dbs[i] = db
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i, db := range dbs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Migrate(ctx, db, logger)
		}()
	}
	wg.Wait()

	for i, err := range errs {
		assert.NoError(t, err, "concurrent migrator %d", i)
	}

	head, err := EmbeddedHeadVersion(DialectPostgres)
	require.NoError(t, err)
	v, err := dbs[0].SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, v)

	// Every table exists exactly once, the sentinel row too.
	var agents int
	require.NoError(t, dbs[0].ReadDB().QueryRow("SELECT count(*) FROM agents").Scan(&agents))
	assert.Equal(t, 1, agents, "exactly one sentinel agent")
}

// TestMigratePostgres_ConcurrentCatchUp pins FR-016's "or behind" half: a
// database sitting at the baseline is brought to the head by several
// concurrent instances without error.
func TestMigratePostgres_ConcurrentCatchUp(t *testing.T) {
	dsn := createTestDatabase(t, testAdminDSN(t))
	ctx := context.Background()
	logger := testLogger()

	db, err := OpenPostgres(ctx, dsn, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, Migrate(ctx, db, logger))

	// Rewind to the baseline: undo every migration written above it, then set
	// the recorded version back. Each new migration adds a line here — that is
	// the price of a test that catches up over more than one step.
	for _, undo := range []string{
		"DROP TABLE instances", // 29
		"ALTER TABLE notification_channels DROP COLUMN secret, DROP COLUMN config", // 30
		"DROP TABLE cve_evaluations", // 31
		"ALTER TABLE containers DROP COLUMN image_version, DROP COLUMN image_source, DROP COLUMN image_url, DROP COLUMN image_description",                                                  // 32
		"ALTER TABLE agents DROP COLUMN os_id, DROP COLUMN os_version_id, DROP COLUMN os_pretty_name, DROP COLUMN os_source, DROP COLUMN os_unavailable_reason, DROP COLUMN os_reported_at", // 33
		"DROP TABLE outbound_heartbeats", // 34
		"DROP TABLE container_uptime_daily, heartbeat_uptime_daily, endpoint_uptime_daily",                                                            // 35
		"ALTER TABLE containers ADD COLUMN alert_channels TEXT",                                                                                       // 36
		"ALTER TABLE escalation_policies ADD COLUMN tags_json TEXT NOT NULL DEFAULT '[]'",                                                             // 36
		"ALTER TABLE alert_triggers ADD COLUMN filter_tags TEXT NOT NULL DEFAULT ''",                                                                  // 36
		"ALTER TABLE containers ADD COLUMN swarm_service_mode TEXT NOT NULL DEFAULT '', ADD COLUMN swarm_desired_replicas INTEGER NOT NULL DEFAULT 0", // 37
		"ALTER TABLE status_components DROP COLUMN override_before_maintenance",                                                                       // 38
		"ALTER TABLE escalation_deliveries DROP CONSTRAINT escalation_deliveries_status_check, ADD CONSTRAINT escalation_deliveries_status_check CHECK(status IN ('pending','sent','failed','abandoned','skipped_maintenance'))", // 38
		"DROP TABLE heartbeat_pauses",                                                                                 // 39
		"DROP INDEX idx_heartbeat_status_deadline",                                                                    // 39
		"ALTER TABLE heartbeats ADD COLUMN active INTEGER NOT NULL DEFAULT 1",                                         // 39
		"CREATE INDEX idx_heartbeat_status_deadline ON heartbeats(status, next_deadline_at) WHERE active=1",           // 39
		"CREATE INDEX idx_heartbeat_active ON heartbeats(active)",                                                     // 39
		"ALTER TABLE alerts DROP COLUMN agent_id",                                                                     // 40
		"DROP INDEX uq_image_updates_agent_name_image_tag",                                                            // 41
		"ALTER TABLE image_updates DROP COLUMN agent_id",                                                              // 41
		"CREATE UNIQUE INDEX uq_image_updates_name_image_tag ON image_updates(container_name, image, latest_tag)",     // 41
		"DROP INDEX uq_heartbeats_ping_token",                                                                         // 42
		"ALTER TABLE heartbeats DROP COLUMN ping_token",                                                               // 42
		"ALTER TABLE status_component_monitors DROP COLUMN label",                                                     // 43
		"ALTER TABLE endpoints DROP COLUMN grandfathered, DROP COLUMN limited",                                        // 44
		"ALTER TABLE cert_monitors DROP COLUMN grandfathered, DROP COLUMN limited, DROP COLUMN inactive_since",        // 44
		"DROP INDEX idx_alerts_resolved_by_id",                                                                        // 45
		"DROP INDEX uq_version_pins_agent_container",                                                                  // 46
		"ALTER TABLE version_pins DROP COLUMN agent_id",                                                               // 46
		"CREATE UNIQUE INDEX uq_version_pins_container ON version_pins(container_id)",                                 // 46
		"DROP INDEX uq_container_cves_agent",                                                                          // 46
		"ALTER TABLE container_cves DROP COLUMN agent_id",                                                             // 46
		"CREATE UNIQUE INDEX uq_container_cves ON container_cves(container_id, cve_id)",                               // 46
		"ALTER TABLE risk_score_history DROP COLUMN agent_id",                                                         // 46
		"ALTER TABLE risk_acknowledgments DROP COLUMN agent_id",                                                       // 46
		"ALTER TABLE risk_acknowledgments ADD UNIQUE (container_external_id, finding_type, finding_key)",              // 46
		"ALTER TABLE digest_baselines DROP COLUMN agent_id, ADD PRIMARY KEY (container_id)",                           // 46
		"DROP INDEX idx_deliveries_due",                                                                               // 47
		"ALTER TABLE notification_deliveries DROP COLUMN event_type, DROP COLUMN payload",                             // 47
		"ALTER TABLE notification_deliveries DROP COLUMN next_attempt_at",                                             // 47
		"ALTER TABLE image_updates DROP COLUMN major_tag",                                                             // 48
		"ALTER TABLE escalation_deliveries DROP COLUMN attempts, DROP COLUMN next_attempt_at, DROP COLUMN created_at", // 50
		"ALTER TABLE version_pins DROP COLUMN container_name",                                                         // 51
		"DROP TABLE mcp_oauth_client",                                                                                 // 52
		"ALTER TABLE alerts DROP COLUMN entity_key",                                                                   // 53
		"ALTER TABLE silence_rules DROP COLUMN entity_key",                                                             // 53
	} {
		_, err = db.ReadDB().Exec(undo)
		require.NoError(t, err, undo)
	}
	_, err = db.ReadDB().Exec("UPDATE schema_migrations SET version = $1, dirty = false", postgresBaselineVersion)
	require.NoError(t, err)

	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		mdb, err := OpenPostgres(ctx, dsn, logger)
		require.NoError(t, err)
		t.Cleanup(func() { _ = mdb.Close() })
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Migrate(ctx, mdb, logger)
		}()
	}
	wg.Wait()

	for i, err := range errs {
		assert.NoError(t, err, "concurrent catch-up %d", i)
	}
	head, err := EmbeddedHeadVersion(DialectPostgres)
	require.NoError(t, err)
	v, err := db.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, v)
	var one int
	require.NoError(t, db.ReadDB().QueryRow("SELECT count(*) FROM instances").Scan(&one))
	assert.Zero(t, one, "instances recreated empty")
}

// TestMigratePostgres_RefusesNewerSchema pins FR-017 on PostgreSQL.
func TestMigratePostgres_RefusesNewerSchema(t *testing.T) {
	dsn := createTestDatabase(t, testAdminDSN(t))
	ctx := context.Background()
	logger := testLogger()

	db, err := OpenPostgres(ctx, dsn, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, Migrate(ctx, db, logger))

	_, err = db.ReadDB().Exec("UPDATE schema_migrations SET version = 999")
	require.NoError(t, err)

	err = Migrate(ctx, db, logger)
	require.ErrorIs(t, err, ErrSchemaNewer)
	assert.Contains(t, err.Error(), "999")
}

// TestMigratePostgres_DirtyBaselineRecovers pins the recovery path on the
// engine whose history starts at the baseline: an install interrupted halfway
// through migration 28 must be recovered to the empty database, not to a
// version 28 - 1 that no file describes.
func TestMigratePostgres_DirtyBaselineRecovers(t *testing.T) {
	dsn := createTestDatabase(t, testAdminDSN(t))
	ctx := context.Background()
	logger := testLogger()

	db, err := OpenPostgres(ctx, dsn, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	// An interrupted baseline: the version is recorded dirty, and the
	// transaction that carried the schema rolled back.
	_, err = db.ReadDB().Exec(`CREATE TABLE schema_migrations (
		version BIGINT NOT NULL PRIMARY KEY, dirty BOOLEAN NOT NULL)`)
	require.NoError(t, err)
	_, err = db.ReadDB().Exec("INSERT INTO schema_migrations (version, dirty) VALUES (28, true)")
	require.NoError(t, err)

	require.NoError(t, Migrate(ctx, db, logger))

	head, err := EmbeddedHeadVersion(DialectPostgres)
	require.NoError(t, err)
	v, err := db.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, v, "the interrupted install must be replayed to the head")

	var agents int
	require.NoError(t, db.ReadDB().QueryRow("SELECT count(*) FROM agents").Scan(&agents))
	assert.Equal(t, 1, agents, "the replayed baseline installs the sentinel agent")
}

// TestMigratePostgres_WaitsForTheInstanceMigrating pins the other half of
// FR-016: the version read and the dirty recovery are inside the lock, not
// only the apply. An instance starting while another migrates must wait for it
// rather than read its in-flight state.
func TestMigratePostgres_WaitsForTheInstanceMigrating(t *testing.T) {
	dsn := createTestDatabase(t, testAdminDSN(t))
	ctx := context.Background()
	logger := testLogger()

	db, err := OpenPostgres(ctx, dsn, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	// Hold the lock the way an instance in the middle of installing does.
	holder, err := db.ReadDB().Conn(ctx)
	require.NoError(t, err)
	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", migrationLockKey)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- Migrate(ctx, db, logger) }()

	select {
	case err := <-done:
		require.Fail(t, "Migrate ran while another instance held the lock", "returned %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", migrationLockKey)
	require.NoError(t, err)
	require.NoError(t, holder.Close())

	require.NoError(t, <-done)
	head, err := EmbeddedHeadVersion(DialectPostgres)
	require.NoError(t, err)
	v, err := db.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, v)
}
