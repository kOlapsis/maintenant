// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/kolapsis/maintenant/internal/heartbeat"
	"github.com/kolapsis/maintenant/internal/uid"
)

// HeartbeatStore implements heartbeat.HeartbeatStore using SQLite.
type HeartbeatStore struct {
	db     *Reader
	writer *Writer
}

// NewHeartbeatStore creates a new SQLite-backed heartbeat store.
func NewHeartbeatStore(d *DB) *HeartbeatStore {
	return &HeartbeatStore{
		db:     d.Reader(),
		writer: d.Writer(),
	}
}

const heartbeatColumns = `id, agent_id, name, status, alert_state,
	interval_seconds, grace_seconds,
	last_ping_at, next_deadline_at, current_run_started_at,
	last_exit_code, last_duration_ms,
	consecutive_failures, consecutive_successes,
	created_at, updated_at, ping_token`

// CreateHeartbeat upserts a heartbeat with the ping token it carries, minting its id when empty.
func (s *HeartbeatStore) CreateHeartbeat(ctx context.Context, h *heartbeat.Heartbeat) (string, error) {
	if h.ID == "" {
		h.ID = uid.New()
	}
	if h.PingToken == "" {
		h.PingToken = uuid.New().String()
	}
	h.AgentID = uid.Agent(h.AgentID)
	now := time.Now().Unix()
	_, err := s.writer.Exec(ctx,
		`INSERT INTO heartbeats (id, agent_id, name, status, alert_state,
			interval_seconds, grace_seconds,
			consecutive_failures, consecutive_successes,
			created_at, updated_at, ping_token)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, interval_seconds=excluded.interval_seconds,
			grace_seconds=excluded.grace_seconds,
			updated_at=excluded.updated_at`,
		h.ID, h.AgentID, h.Name, string(heartbeat.StatusNew), string(heartbeat.AlertNormal),
		h.IntervalSeconds, h.GraceSeconds,
		now, now, h.PingToken,
	)
	if err != nil {
		return "", fmt.Errorf("insert heartbeat: %w", err)
	}
	h.CreatedAt = time.Unix(now, 0)
	h.UpdatedAt = time.Unix(now, 0)
	return h.ID, nil
}

func (s *HeartbeatStore) GetHeartbeatByID(ctx context.Context, id string) (*heartbeat.Heartbeat, error) {
	return s.scanHeartbeat(s.db.QueryRowContext(ctx,
		`SELECT `+heartbeatColumns+` FROM heartbeats WHERE id=?`, id))
}

func (s *HeartbeatStore) ListHeartbeats(ctx context.Context, opts heartbeat.ListHeartbeatsOpts) ([]*heartbeat.Heartbeat, error) {
	query := `SELECT ` + heartbeatColumns + ` FROM heartbeats WHERE 1=1`
	var args []interface{}

	if opts.Status != "" {
		query += ` AND status=?`
		args = append(args, opts.Status)
	}
	if opts.AgentFilter != nil {
		if *opts.AgentFilter == "local" {
			query += ` AND agent_id=?`
			args = append(args, uid.LocalAgent)
		} else {
			query += ` AND agent_id=?`
			args = append(args, *opts.AgentFilter)
		}
	}

	query += ` ORDER BY created_at DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list heartbeats: %w", err)
	}
	defer func(rows *sql.Rows) {
		_ = rows.Close()
	}(rows)

	var results []*heartbeat.Heartbeat
	for rows.Next() {
		h, err := s.scanHeartbeat(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, h)
	}
	return results, rows.Err()
}

func (s *HeartbeatStore) UpdateHeartbeat(ctx context.Context, id string, input heartbeat.UpdateHeartbeatInput) error {
	now := time.Now().Unix()
	query := `UPDATE heartbeats SET updated_at=?`
	args := []interface{}{now}

	if input.Name != nil {
		query += `, name=?`
		args = append(args, *input.Name)
	}
	if input.IntervalSeconds != nil {
		query += `, interval_seconds=?`
		args = append(args, *input.IntervalSeconds)
	}
	if input.GraceSeconds != nil {
		query += `, grace_seconds=?`
		args = append(args, *input.GraceSeconds)
	}
	if input.IntervalSeconds != nil || input.GraceSeconds != nil {
		// Every SET expression reads the row as it was before this UPDATE, so the shift uses the old window.
		query += `, next_deadline_at = CASE WHEN status IN ('up','started')
			THEN next_deadline_at - interval_seconds - grace_seconds + COALESCE(?, interval_seconds) + COALESCE(?, grace_seconds)
			ELSE next_deadline_at END`
		args = append(args, input.IntervalSeconds, input.GraceSeconds)
	}

	query += ` WHERE id=?`
	args = append(args, id)

	_, err := s.writer.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("update heartbeat %s: %w", id, err)
	}
	return nil
}

// DeleteHeartbeat removes a heartbeat; its pings, executions, pauses and daily uptime go with it.
func (s *HeartbeatStore) DeleteHeartbeat(ctx context.Context, id string) error {
	_, err := s.writer.Exec(ctx, `DELETE FROM heartbeats WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("delete heartbeat %s: %w", id, err)
	}
	return nil
}

func (s *HeartbeatStore) UpdateHeartbeatState(ctx context.Context, id string,
	status heartbeat.HeartbeatStatus, alertState heartbeat.AlertState,
	lastPingAt *time.Time, nextDeadlineAt *time.Time, currentRunStartedAt *time.Time,
	lastExitCode *int, lastDurationMs *int64,
	consecutiveFailures, consecutiveSuccesses int) error {

	now := time.Now().Unix()
	var lastPingUnix, deadlineUnix, runStartUnix interface{}
	if lastPingAt != nil {
		lastPingUnix = lastPingAt.Unix()
	}
	if nextDeadlineAt != nil {
		deadlineUnix = nextDeadlineAt.Unix()
	}
	if currentRunStartedAt != nil {
		runStartUnix = currentRunStartedAt.Unix()
	}

	_, err := s.writer.Exec(ctx,
		`UPDATE heartbeats SET status=?, alert_state=?,
			last_ping_at=?, next_deadline_at=?, current_run_started_at=?,
			last_exit_code=?, last_duration_ms=?,
			consecutive_failures=?, consecutive_successes=?,
			updated_at=?
		WHERE id=?`,
		string(status), string(alertState),
		lastPingUnix, deadlineUnix, runStartUnix,
		lastExitCode, lastDurationMs,
		consecutiveFailures, consecutiveSuccesses,
		now, id,
	)
	if err != nil {
		return fmt.Errorf("update heartbeat state %s: %w", id, err)
	}
	return nil
}

// TransitionHeartbeatState writes a new state only while the row still has the status and deadline the caller read, and reports whether it did.
func (s *HeartbeatStore) TransitionHeartbeatState(ctx context.Context, id string,
	fromStatus heartbeat.HeartbeatStatus, fromDeadline *time.Time,
	status heartbeat.HeartbeatStatus, alertState heartbeat.AlertState,
	lastPingAt *time.Time, nextDeadlineAt *time.Time, currentRunStartedAt *time.Time,
	lastExitCode *int, lastDurationMs *int64,
	consecutiveFailures, consecutiveSuccesses int) (bool, error) {

	var lastPingUnix, deadlineUnix, runStartUnix interface{}
	if lastPingAt != nil {
		lastPingUnix = lastPingAt.Unix()
	}
	if nextDeadlineAt != nil {
		deadlineUnix = nextDeadlineAt.Unix()
	}
	if currentRunStartedAt != nil {
		runStartUnix = currentRunStartedAt.Unix()
	}

	query := `UPDATE heartbeats SET status=?, alert_state=?,
			last_ping_at=?, next_deadline_at=?, current_run_started_at=?,
			last_exit_code=?, last_duration_ms=?,
			consecutive_failures=?, consecutive_successes=?,
			updated_at=?
		WHERE id=? AND status=? AND `
	args := []interface{}{
		string(status), string(alertState),
		lastPingUnix, deadlineUnix, runStartUnix,
		lastExitCode, lastDurationMs,
		consecutiveFailures, consecutiveSuccesses,
		time.Now().Unix(), id, string(fromStatus),
	}
	if fromDeadline == nil {
		query += `next_deadline_at IS NULL`
	} else {
		query += `next_deadline_at=?`
		args = append(args, fromDeadline.Unix())
	}

	res, err := s.writer.Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("transition heartbeat state %s: %w", id, err)
	}
	return res.RowsAffected == 1, nil
}

// PostponeOverdueDeadlines moves every passed deadline of an up or started heartbeat to now plus its interval and grace.
func (s *HeartbeatStore) PostponeOverdueDeadlines(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.writer.Exec(ctx,
		`UPDATE heartbeats SET next_deadline_at = CAST(? AS BIGINT) + interval_seconds + grace_seconds, updated_at=?
		WHERE status IN ('up', 'started') AND next_deadline_at IS NOT NULL AND next_deadline_at<?`,
		now.Unix(), now.Unix(), now.Unix())
	if err != nil {
		return 0, fmt.Errorf("postpone overdue heartbeat deadlines: %w", err)
	}
	return res.RowsAffected, nil
}

const endPauseSQL = `UPDATE heartbeat_pauses SET resumed_at=? WHERE heartbeat_id=? AND resumed_at IS NULL`

// PauseHeartbeat stops monitoring a heartbeat from at on, and records when the pause began.
func (s *HeartbeatStore) PauseHeartbeat(ctx context.Context, id string, at time.Time) error {
	return s.writer.Tx(ctx, func(ctx context.Context, tx *Tx) error {
		// Pausing stops monitoring, so alert_state must not stay stuck on alerting.
		if _, err := tx.ExecContext(ctx,
			`UPDATE heartbeats SET status='paused', alert_state='normal', next_deadline_at=NULL, updated_at=? WHERE id=?`,
			at.Unix(), id); err != nil {
			return fmt.Errorf("pause heartbeat %s: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO heartbeat_pauses (id, heartbeat_id, paused_at) VALUES (?, ?, ?)`,
			uid.New(), id, at.Unix()); err != nil {
			return fmt.Errorf("record pause of heartbeat %s: %w", id, err)
		}
		return nil
	})
}

// ResumeHeartbeat puts a paused heartbeat back to monitoring from at on, and closes its pause.
func (s *HeartbeatStore) ResumeHeartbeat(ctx context.Context, id string, at, nextDeadlineAt time.Time) error {
	return s.writer.Tx(ctx, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE heartbeats SET status='up', next_deadline_at=?, updated_at=? WHERE id=?`,
			nextDeadlineAt.Unix(), at.Unix(), id); err != nil {
			return fmt.Errorf("resume heartbeat %s: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx, endPauseSQL, at.Unix(), id); err != nil {
			return fmt.Errorf("close pause of heartbeat %s: %w", id, err)
		}
		return nil
	})
}

// EndPause closes the open pause of a heartbeat when a ping puts it back to monitoring.
func (s *HeartbeatStore) EndPause(ctx context.Context, id string, at time.Time) error {
	if _, err := s.writer.Exec(ctx, endPauseSQL, at.Unix(), id); err != nil {
		return fmt.Errorf("close pause of heartbeat %s: %w", id, err)
	}
	return nil
}

func (s *HeartbeatStore) ListOverdueHeartbeats(ctx context.Context, now time.Time) ([]*heartbeat.Heartbeat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+heartbeatColumns+` FROM heartbeats
		WHERE status IN ('up', 'started') AND next_deadline_at IS NOT NULL AND next_deadline_at<?`,
		now.Unix())
	if err != nil {
		return nil, fmt.Errorf("list overdue heartbeats: %w", err)
	}
	defer func(rows *sql.Rows) {
		_ = rows.Close()
	}(rows)

	var results []*heartbeat.Heartbeat
	for rows.Next() {
		h, err := s.scanHeartbeat(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, h)
	}
	return results, rows.Err()
}

func (s *HeartbeatStore) CountActiveHeartbeats(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM heartbeats`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count active heartbeats: %w", err)
	}
	return count, nil
}

// CountConfigured satisfies the telemetry counter interface uniformly across
// stores, paused heartbeats included. See specs/015-shm-telemetry.
func (s *HeartbeatStore) CountConfigured(ctx context.Context) (int, error) {
	return s.CountActiveHeartbeats(ctx)
}

// --- Pings ---

func (s *HeartbeatStore) InsertPing(ctx context.Context, p *heartbeat.HeartbeatPing) (string, error) {
	p.ID = uid.New()
	_, err := s.writer.Exec(ctx,
		`INSERT INTO heartbeat_pings (id, heartbeat_id, ping_type, exit_code, source_ip, http_method, payload, timestamp)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.HeartbeatID, string(p.PingType), p.ExitCode, p.SourceIP, p.HTTPMethod, p.Payload, p.Timestamp.Unix(),
	)
	if err != nil {
		return "", fmt.Errorf("insert ping: %w", err)
	}
	return p.ID, nil
}

func (s *HeartbeatStore) ListPings(ctx context.Context, heartbeatID string, opts heartbeat.ListPingsOpts) ([]*heartbeat.HeartbeatPing, int, error) {
	return listPage(ctx, s.db, pageQuery{
		what:     "pings",
		countSQL: `SELECT COUNT(*) FROM heartbeat_pings WHERE heartbeat_id=?`,
		selectSQL: `SELECT id, heartbeat_id, ping_type, exit_code, source_ip, http_method, payload, timestamp
		FROM heartbeat_pings WHERE heartbeat_id=? ORDER BY timestamp DESC`,
		args:         []any{heartbeatID},
		limit:        opts.Limit,
		offset:       opts.Offset,
		defaultLimit: 50,
	}, scanPingRow)
}

// --- Executions ---

func (s *HeartbeatStore) InsertExecution(ctx context.Context, e *heartbeat.HeartbeatExecution) (string, error) {
	e.ID = uid.New()
	var startedAtUnix, completedAtUnix interface{}
	if e.StartedAt != nil {
		startedAtUnix = e.StartedAt.Unix()
	}
	if e.CompletedAt != nil {
		completedAtUnix = e.CompletedAt.Unix()
	}

	_, err := s.writer.Exec(ctx,
		`INSERT INTO heartbeat_executions (id, heartbeat_id, started_at, completed_at, duration_ms, exit_code, outcome, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.HeartbeatID, startedAtUnix, completedAtUnix, e.DurationMs, e.ExitCode, string(e.Outcome), e.Payload,
	)
	if err != nil {
		return "", fmt.Errorf("insert execution: %w", err)
	}
	return e.ID, nil
}

func (s *HeartbeatStore) UpdateExecution(ctx context.Context, id string, completedAt *time.Time, durationMs *int64, exitCode *int, outcome heartbeat.ExecutionOutcome, payload *string) error {
	var completedAtUnix interface{}
	if completedAt != nil {
		completedAtUnix = completedAt.Unix()
	}

	_, err := s.writer.Exec(ctx,
		`UPDATE heartbeat_executions SET completed_at=?, duration_ms=?, exit_code=?, outcome=?, payload=? WHERE id=?`,
		completedAtUnix, durationMs, exitCode, string(outcome), payload, id,
	)
	if err != nil {
		return fmt.Errorf("update execution %s: %w", id, err)
	}
	return nil
}

// GetCurrentExecution returns the latest in-progress execution. Execution ids
// are time-ordered UUIDv7, so ORDER BY id DESC yields the most recent.
func (s *HeartbeatStore) GetCurrentExecution(ctx context.Context, heartbeatID string) (*heartbeat.HeartbeatExecution, error) {
	e, err := scanExecution(s.db.QueryRowContext(ctx,
		`SELECT id, heartbeat_id, started_at, completed_at, duration_ms, exit_code, outcome, payload
		FROM heartbeat_executions WHERE heartbeat_id=? AND outcome='in_progress'
		ORDER BY id DESC LIMIT 1`, heartbeatID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

func (s *HeartbeatStore) ListExecutions(ctx context.Context, heartbeatID string, opts heartbeat.ListExecutionsOpts) ([]*heartbeat.HeartbeatExecution, int, error) {
	var since int64
	if opts.Since != nil {
		since = opts.Since.Unix()
	}
	const where = ` FROM heartbeat_executions WHERE heartbeat_id=? AND COALESCE(completed_at, started_at, 0)>=?`
	return listPage(ctx, s.db, pageQuery{
		what:     "executions",
		countSQL: `SELECT COUNT(*)` + where,
		selectSQL: `SELECT id, heartbeat_id, started_at, completed_at, duration_ms, exit_code, outcome, payload` +
			where + ` ORDER BY id DESC`,
		args:         []any{heartbeatID, since},
		limit:        opts.Limit,
		offset:       opts.Offset,
		defaultLimit: 20,
	}, scanExecution)
}

// --- Retention ---

func (s *HeartbeatStore) DeletePingsBefore(ctx context.Context, before time.Time, batchSize int) (int64, error) {
	deleted, _, err := s.deletePingsBefore(ctx, before, batchOpts{batchSize: batchSize})
	return deleted, err
}

func (s *HeartbeatStore) deletePingsBefore(ctx context.Context, before time.Time, o batchOpts) (int64, bool, error) {
	return deleteRowsBefore(ctx, s.writer, o, "heartbeat_pings", "timestamp", before)
}

func (s *HeartbeatStore) DeleteExecutionsBefore(ctx context.Context, before time.Time, batchSize int) (int64, error) {
	deleted, _, err := s.deleteExecutionsBefore(ctx, before, batchOpts{batchSize: batchSize})
	return deleted, err
}

func (s *HeartbeatStore) deleteExecutionsBefore(ctx context.Context, before time.Time, o batchOpts) (int64, bool, error) {
	return deleteRowsWhere(ctx, s.writer, o, "heartbeat_executions",
		"completed_at IS NOT NULL AND completed_at<?", before.Unix())
}

func (s *HeartbeatStore) deletePausesBefore(ctx context.Context, before time.Time, o batchOpts) (int64, bool, error) {
	return deleteRowsWhere(ctx, s.writer, o, "heartbeat_pauses",
		"resumed_at IS NOT NULL AND resumed_at<?", before.Unix())
}

// --- Scanners ---

func (s *HeartbeatStore) scanHeartbeat(row rowScanner) (*heartbeat.Heartbeat, error) {
	var h heartbeat.Heartbeat
	var lastPingAt, nextDeadlineAt, currentRunStartedAt, lastExitCode, lastDurationMs sql.NullInt64
	var createdAt, updatedAt int64

	err := row.Scan(
		&h.ID, &h.AgentID, &h.Name, &h.Status, &h.AlertState,
		&h.IntervalSeconds, &h.GraceSeconds,
		&lastPingAt, &nextDeadlineAt, &currentRunStartedAt,
		&lastExitCode, &lastDurationMs,
		&h.ConsecutiveFailures, &h.ConsecutiveSuccesses,
		&createdAt, &updatedAt, &h.PingToken,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("scan heartbeat: %w", err)
	}

	h.CreatedAt = time.Unix(createdAt, 0)
	h.UpdatedAt = time.Unix(updatedAt, 0)

	if lastPingAt.Valid {
		t := time.Unix(lastPingAt.Int64, 0)
		h.LastPingAt = &t
	}
	if nextDeadlineAt.Valid {
		t := time.Unix(nextDeadlineAt.Int64, 0)
		h.NextDeadlineAt = &t
	}
	if currentRunStartedAt.Valid {
		t := time.Unix(currentRunStartedAt.Int64, 0)
		h.CurrentRunStartedAt = &t
	}
	if lastExitCode.Valid {
		v := int(lastExitCode.Int64)
		h.LastExitCode = &v
	}
	if lastDurationMs.Valid {
		v := lastDurationMs.Int64
		h.LastDurationMs = &v
	}

	return &h, nil
}

func scanPingRow(row rowScanner) (*heartbeat.HeartbeatPing, error) {
	var p heartbeat.HeartbeatPing
	var exitCode sql.NullInt64
	var payload sql.NullString
	var ts int64

	err := row.Scan(
		&p.ID, &p.HeartbeatID, &p.PingType, &exitCode,
		&p.SourceIP, &p.HTTPMethod, &payload, &ts,
	)
	if err != nil {
		return nil, fmt.Errorf("scan ping: %w", err)
	}

	p.Timestamp = time.Unix(ts, 0)
	if exitCode.Valid {
		v := int(exitCode.Int64)
		p.ExitCode = &v
	}
	if payload.Valid {
		p.Payload = &payload.String
	}

	return &p, nil
}

func scanExecution(row rowScanner) (*heartbeat.HeartbeatExecution, error) {
	var e heartbeat.HeartbeatExecution
	var startedAt, completedAt, durationMs, exitCode sql.NullInt64
	var payload sql.NullString

	err := row.Scan(
		&e.ID, &e.HeartbeatID, &startedAt, &completedAt,
		&durationMs, &exitCode, &e.Outcome, &payload,
	)
	if err != nil {
		return nil, fmt.Errorf("scan execution: %w", err)
	}

	if startedAt.Valid {
		t := time.Unix(startedAt.Int64, 0)
		e.StartedAt = &t
	}
	if completedAt.Valid {
		t := time.Unix(completedAt.Int64, 0)
		e.CompletedAt = &t
	}
	if durationMs.Valid {
		v := durationMs.Int64
		e.DurationMs = &v
	}
	if exitCode.Valid {
		v := int(exitCode.Int64)
		e.ExitCode = &v
	}
	if payload.Valid {
		e.Payload = &payload.String
	}

	return &e, nil
}

// GetHeartbeatByPingToken returns the heartbeat answering to a ping token, or nil when none does.
func (s *HeartbeatStore) GetHeartbeatByPingToken(ctx context.Context, token string) (*heartbeat.Heartbeat, error) {
	return s.scanHeartbeat(s.db.QueryRowContext(ctx,
		`SELECT `+heartbeatColumns+` FROM heartbeats WHERE ping_token=?`, token))
}

// RotatePingToken replaces the ping token of a heartbeat.
func (s *HeartbeatStore) RotatePingToken(ctx context.Context, id, token string) error {
	res, err := s.writer.Exec(ctx,
		`UPDATE heartbeats SET ping_token=?, updated_at=? WHERE id=?`, token, time.Now().Unix(), id)
	if err != nil {
		return fmt.Errorf("rotate ping token of heartbeat %s: %w", id, err)
	}
	if res.RowsAffected == 0 {
		return heartbeat.ErrHeartbeatNotFound
	}
	return nil
}
