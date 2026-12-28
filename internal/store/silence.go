// Copyright 2026 Benjamin Touchard (kOlapsis)
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/kolapsis/maintenant/internal/alert"
	"github.com/kolapsis/maintenant/internal/uid"
)

// SilenceStoreImpl implements alert.SilenceStore using SQLite.
type SilenceStoreImpl struct {
	db     *Reader
	writer *Writer
}

// NewSilenceStore creates a new SQLite-backed silence store.
func NewSilenceStore(d *DB) *SilenceStoreImpl {
	return &SilenceStoreImpl{
		db:     d.Reader(),
		writer: d.Writer(),
	}
}

func (s *SilenceStoreImpl) InsertSilenceRule(ctx context.Context, rule *alert.SilenceRule) (string, error) {
	rule.ID = uid.New()
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = time.Now().UTC()
	}
	_, err := s.writer.Exec(ctx,
		`INSERT INTO silence_rules (id, entity_type, entity_id, entity_key, source, reason, starts_at, duration_seconds, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rule.ID, NullableString(rule.EntityType), nullableStrPtr(rule.EntityID), NullableString(rule.EntityKey), NullableString(rule.Source),
		NullableString(rule.Reason),
		rule.StartsAt.Unix(), rule.DurationSeconds, rule.CreatedAt.Unix(),
	)
	if err != nil {
		return "", fmt.Errorf("insert silence rule: %w", err)
	}
	return rule.ID, nil
}

func (s *SilenceStoreImpl) ListSilenceRules(ctx context.Context, activeOnly bool) ([]*alert.SilenceRule, error) {
	query := `SELECT id, entity_type, entity_id, entity_key, source, reason, starts_at, duration_seconds, cancelled_at, created_at
		FROM silence_rules`

	var args []interface{}
	if activeOnly {
		query += ` WHERE cancelled_at IS NULL
			AND (starts_at + duration_seconds) > ?`
		args = append(args, time.Now().Unix())
	}

	query += ` ORDER BY created_at DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list silence rules: %w", err)
	}
	defer func(rows *sql.Rows) {
		_ = rows.Close()
	}(rows)

	var rules []*alert.SilenceRule
	for rows.Next() {
		r, err := scanSilenceRow(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, rows.Err()
}

func (s *SilenceStoreImpl) CancelSilenceRule(ctx context.Context, id string) error {
	_, err := s.writer.Exec(ctx,
		`UPDATE silence_rules SET cancelled_at = ? WHERE id = ?`,
		time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("cancel silence rule: %w", err)
	}
	return nil
}

func (s *SilenceStoreImpl) GetActiveSilenceRules(ctx context.Context) ([]*alert.SilenceRule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, entity_type, entity_id, entity_key, source, reason, starts_at, duration_seconds, cancelled_at, created_at
		FROM silence_rules
		WHERE cancelled_at IS NULL
			AND (starts_at + duration_seconds) > ?`, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("get active silence rules: %w", err)
	}
	defer func(rows *sql.Rows) {
		_ = rows.Close()
	}(rows)

	var rules []*alert.SilenceRule
	for rows.Next() {
		r, err := scanSilenceRow(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, rows.Err()
}

func (s *SilenceStoreImpl) deleteEndedBefore(ctx context.Context, before time.Time, o batchOpts) (int64, bool, error) {
	return deleteRowsWhere(ctx, s.writer, o, "silence_rules",
		`(starts_at + duration_seconds < ? OR cancelled_at < ?)`, before.Unix(), before.Unix())
}

func scanSilenceRow(rows *sql.Rows) (*alert.SilenceRule, error) {
	r := &alert.SilenceRule{}
	var entityType, source, reason, entityID, entityKey sql.NullString
	var startsAt, createdAt int64
	var cancelledAt sql.NullInt64

	err := rows.Scan(&r.ID, &entityType, &entityID, &entityKey, &source, &reason,
		&startsAt, &r.DurationSeconds, &cancelledAt, &createdAt)
	if err != nil {
		return nil, err
	}

	if entityType.Valid {
		r.EntityType = entityType.String
	}
	if entityKey.Valid {
		r.EntityKey = entityKey.String
	}
	if entityID.Valid {
		v := entityID.String
		r.EntityID = &v
	}
	if source.Valid {
		r.Source = source.String
	}
	if reason.Valid {
		r.Reason = reason.String
	}
	r.StartsAt = time.Unix(startsAt, 0)
	r.CreatedAt = time.Unix(createdAt, 0)
	if cancelledAt.Valid {
		t := time.Unix(cancelledAt.Int64, 0)
		r.CancelledAt = &t
	}

	// Compute derived fields
	r.ExpiresAt = r.StartsAt.Add(time.Duration(r.DurationSeconds) * time.Second)
	r.IsActive = r.CancelledAt == nil && r.ExpiresAt.After(time.Now())

	return r, nil
}
