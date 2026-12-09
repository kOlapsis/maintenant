// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/mattn/go-sqlite3"
)

// driverName registers our own driver so every pooled connection gets the
// per-connection PRAGMAs below. They are not persisted in the database file and
// the go-sqlite3 DSN parser does not accept them, so a ConnectHook is the only
// way to apply them to connections the pool opens later.
const driverName = "sqlite3_maintenant"

func init() {
	// These bound the WAL. Without journal_size_limit the -wal file grows
	// without limit on a continuously written database and is only truncated
	// when the process restarts.
	pragmas := []string{
		"PRAGMA wal_autocheckpoint = 1000",     // pages, ~4 MB
		"PRAGMA journal_size_limit = 67108864", // 64 MiB
	}
	sql.Register(driverName, &sqlite3.SQLiteDriver{
		ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			for _, p := range pragmas {
				if _, err := conn.Exec(p, nil); err != nil {
					return fmt.Errorf("exec pragma %q: %w", p, err)
				}
			}
			return nil
		},
	})
}

// DB wraps a SQLite database connection with maintenant configuration.
type DB struct {
	db      *sql.DB
	writer  *Writer
	logger  *slog.Logger
	dialect Dialect

	// dsn is the raw PostgreSQL connection string; kept private, only ever
	// exposed through RedactDSN/DSNHost/DSNDatabase. Empty on SQLite.
	dsn string

	// incrementalVacuum records whether the file header allows reclaiming pages
	// without a full VACUUM. Databases created before auto_vacuum was set stay
	// in NONE mode for good, and incremental_vacuum is a no-op on them.
	incrementalVacuum bool
}

// Open creates and configures a SQLite database connection with WAL mode. It
// is the default and the only storage an agent ever uses; OpenPostgres is its
// counterpart for an operator-supplied server database.
//
// The PRAGMAs below are the SQLite-specific part. Everything else — the schema
// (uuid_schema.sql) and the queries — stays in the portable common subset
// (TEXT/BIGINT/INTEGER ids and timestamps, ON CONFLICT upserts, `?`
// placeholders, no AUTOINCREMENT), and the few genuine differences go through
// Dialect.
func Open(dbPath string, logger *slog.Logger) (*DB, error) {
	return OpenWithOptions(dbPath, Options{}, logger)
}

// Synchronous levels accepted for the SQLite journal.
const (
	SynchronousNormal = "NORMAL"
	SynchronousFull   = "FULL"
)

// Options carries the SQLite settings an operator may tune; the zero value is the historical configuration.
type Options struct {
	Synchronous string // NORMAL (empty means NORMAL) or FULL
}

// NormalizeSynchronous validates a synchronous level and returns it uppercased, empty meaning NORMAL.
func NormalizeSynchronous(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "":
		return SynchronousNormal, nil
	case SynchronousNormal:
		return SynchronousNormal, nil
	case SynchronousFull:
		return SynchronousFull, nil
	default:
		return "", fmt.Errorf("invalid sqlite synchronous level %q: accepted values are %s and %s",
			raw, SynchronousNormal, SynchronousFull)
	}
}

func sqliteDSN(dbPath, synchronous string) string {
	// auto_vacuum has to be part of the DSN, not a later Exec: switching to WAL
	// writes the file header, and once that is done the pragma is silently
	// ignored. The driver applies the DSN pragmas in the working order.
	return fmt.Sprintf("file:%s?_journal_mode=WAL&_auto_vacuum=incremental&_busy_timeout=5000&_synchronous=%s&_cache_size=-8000&_foreign_keys=ON",
		dbPath, synchronous)
}

// OpenWithOptions is Open with the operator-tunable SQLite settings made explicit.
func OpenWithOptions(dbPath string, opts Options, logger *slog.Logger) (*DB, error) {
	synchronous, err := NormalizeSynchronous(opts.Synchronous)
	if err != nil {
		return nil, err
	}
	dsn := sqliteDSN(dbPath, synchronous)

	f, err := os.OpenFile(dbPath, os.O_RDWR|os.O_CREATE, 0o600) // #nosec G304 -- operator-configured database path
	if err != nil {
		return nil, fmt.Errorf("create sqlite file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("create sqlite file: %w", err)
	}

	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// The writer goroutine and the readers share these connections: close a cursor before running another query.
	db.SetMaxOpenConns(4)

	sdb := &DB{
		db:      db,
		writer:  NewWriter(db, DialectSQLite, logger),
		logger:  logger,
		dialect: DialectSQLite,
	}
	if err := checkSynchronous(db, synchronous); err != nil {
		_ = db.Close()
		return nil, err
	}
	sdb.readStorageMode(synchronous)

	return sdb, nil
}

// checkSynchronous refuses a database whose journal does not run at the requested synchronous level.
func checkSynchronous(db *sql.DB, want string) error {
	var got int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&got); err != nil {
		return fmt.Errorf("read sqlite synchronous level: %w", err)
	}
	levels := map[string]int{SynchronousNormal: 1, SynchronousFull: 2}
	if got != levels[want] {
		return fmt.Errorf("sqlite synchronous level is %d, want %d (%s)", got, levels[want], want)
	}
	return nil
}

// readStorageMode reports the settings that decide whether freed pages ever
// return to the filesystem, and records the answer for the retention cleanup.
func (d *DB) readStorageMode(synchronous string) {
	var autoVacuum, pageSize, freelist int
	row := d.db.QueryRow("PRAGMA auto_vacuum")
	if err := row.Scan(&autoVacuum); err != nil {
		d.logger.Warn("sqlite: cannot read storage mode", "error", err)
		return
	}
	_ = d.db.QueryRow("PRAGMA page_size").Scan(&pageSize)
	_ = d.db.QueryRow("PRAGMA freelist_count").Scan(&freelist)

	modes := map[int]string{0: "none", 1: "full", 2: "incremental"}
	mode, ok := modes[autoVacuum]
	if !ok {
		mode = fmt.Sprintf("unknown(%d)", autoVacuum)
	}
	d.incrementalVacuum = autoVacuum == 2

	d.logger.Info("sqlite storage",
		"synchronous", synchronous,
		"auto_vacuum", mode,
		"page_size", pageSize,
		"freelist_pages", freelist)
	if autoVacuum == 0 {
		d.logger.Warn("sqlite: auto_vacuum is NONE, space freed by retention stays inside the file; run a manual VACUUM to return it to the filesystem",
			"reclaimable_pages", freelist)
	}
}

// StartWriter starts the single-writer goroutine.
func (d *DB) StartWriter(ctx context.Context) {
	d.writer.Start(ctx)
}

// Writer returns the serialized to write channel.
func (d *DB) Writer() *Writer {
	return d.writer
}

// ReadDB returns the underlying sql.DB for read operations.
func (d *DB) ReadDB() *sql.DB {
	return d.db
}

// Dialect returns the engine this DB was opened with.
func (d *DB) Dialect() Dialect {
	return d.dialect
}

// Engine returns the engine name for logs, health and telemetry.
func (d *DB) Engine() string {
	return d.dialect.String()
}

// PingContext reports whether the database answers right now.
func (d *DB) PingContext(ctx context.Context) error {
	return d.db.PingContext(ctx)
}

// Reader is the read handle stores keep: the same QueryContext /
// QueryRowContext / ExecContext surface as *sql.DB, with `?` placeholders
// rebound for the active engine.
type Reader struct {
	db      *sql.DB
	dialect Dialect
}

func (d *DB) Reader() *Reader {
	return &Reader{db: d.db, dialect: d.dialect}
}

func (r *Reader) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return r.db.QueryContext(ctx, r.dialect.Rebind(query), args...)
}

func (r *Reader) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return r.db.QueryRowContext(ctx, r.dialect.Rebind(query), args...)
}

func (r *Reader) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return r.db.ExecContext(ctx, r.dialect.Rebind(query), args...)
}

// Dialect returns the engine this reader rebinds for.
func (r *Reader) Dialect() Dialect {
	return r.dialect
}

// Close closes the database connection.
func (d *DB) Close() error {
	return d.db.Close()
}
