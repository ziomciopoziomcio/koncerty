package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database connection and timezone configuration.
type Store struct {
	db  *sql.DB
	loc *time.Location
}

// Open initializes the SQLite database with WAL mode, foreign keys, and schema migrations.
func Open(path string, loc *time.Location) (*Store, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create db directory: %w", err)
			}
		}
	}

	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite handles concurrent readers well in WAL mode, but single connection
	// serializes writes cleanly without SQLITE_BUSY contention inside Go.
	sqlDB.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := sqlDB.Exec(p); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("exec %q: %w", p, err)
		}
	}

	s := &Store{db: sqlDB, loc: loc}
	if err := s.migrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close closes the underlying database handle.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping verifies database connectivity.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *Store) migrate(ctx context.Context) error {
	schema := `
CREATE TABLE IF NOT EXISTS concerts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	slug TEXT NOT NULL UNIQUE,
	title TEXT NOT NULL,
	subtitle TEXT NOT NULL DEFAULT '',
	event_date TEXT NOT NULL,
	planned_start_time TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'UPCOMING',
	actual_start_at TEXT,
	manual_offset_minutes INTEGER NOT NULL DEFAULT 0,
	ticker_message TEXT NOT NULL DEFAULT '',
	control_password_hash TEXT NOT NULL DEFAULT '',
	control_pin TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS program_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	concert_id INTEGER NOT NULL REFERENCES concerts(id) ON DELETE CASCADE,
	position INTEGER NOT NULL,
	item_type TEXT NOT NULL DEFAULT 'PERFORMANCE',
	performer_name TEXT NOT NULL,
	piece_title TEXT NOT NULL DEFAULT '',
	accompanist TEXT NOT NULL DEFAULT '',
	planned_duration_minutes INTEGER NOT NULL DEFAULT 5,
	status TEXT NOT NULL DEFAULT 'PENDING',
	actual_start_at TEXT,
	actual_end_at TEXT,
	notes TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_program_items_concert_pos ON program_items(concert_id, position);
CREATE INDEX IF NOT EXISTS idx_concerts_event_date ON concerts(event_date, planned_start_time);
`
	_, err := s.db.ExecContext(ctx, schema)
	return err
}

func (s *Store) formatTimePtr(t *time.Time) sql.NullString {
	if t == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: t.In(s.loc).Format(time.RFC3339Nano), Valid: true}
}

func (s *Store) formatTime(t time.Time) string {
	return t.In(s.loc).Format(time.RFC3339Nano)
}

func (s *Store) parseTimePtr(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, ns.String)
	if err != nil {
		t, err = time.Parse(time.RFC3339, ns.String)
		if err != nil {
			return nil, err
		}
	}
	lt := t.In(s.loc)
	return &lt, nil
}

func (s *Store) parseTime(str string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, str)
	if err != nil {
		t, err = time.Parse(time.RFC3339, str)
		if err != nil {
			return time.Time{}, err
		}
	}
	return t.In(s.loc), nil
}
