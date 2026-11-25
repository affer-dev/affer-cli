// Package store persists sessions, messages, parts and file snapshots
// in a SQLite database (modernc.org/sqlite, CGO-free).
package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store is a handle to the affer session database.
type Store struct {
	db *sql.DB
}

// Open opens (creating if necessary) the database at dbPath, applies
// pragmas and runs embedded migrations in order.
func Open(dbPath string) (*Store, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("store: create db dir: %w", err)
		}
	}
	dsn := "file:" + dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the underlying handle (read-only use).
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS _migrations(
		name TEXT PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: create _migrations: %w", err)
	}
	for _, m := range migrations {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM _migrations WHERE name = ?`, m.name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if err := execMigration(tx, m.sql); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(`INSERT INTO _migrations(name, applied_at) VALUES(?, ?)`, m.name, time.Now().UnixMilli()); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: record migration %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %s: %w", m.name, err)
		}
	}
	return nil
}

type migration struct {
	name string
	sql  string
}

// execMigration runs each statement of a migration inside the given
// transaction, tolerating duplicate-column ALTER errors so migrations
// are safe to re-run against partially upgraded databases.
func execMigration(tx *sql.Tx, script string) error {
	for _, stmt := range splitStatements(script) {
		if stmt == "" {
			continue
		}
		if _, err := tx.Exec(stmt); err != nil {
			if strings.Contains(err.Error(), "duplicate column name") {
				continue
			}
			return err
		}
	}
	return nil
}

// splitStatements splits a SQL script on semicolons outside quotes.
func splitStatements(script string) []string {
	var out []string
	var cur strings.Builder
	inString := false
	for _, r := range script {
		switch {
		case r == '\'':
			inString = !inString
			cur.WriteRune(r)
		case r == ';' && !inString:
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	out = append(out, strings.TrimSpace(cur.String()))
	return out
}

// migrations are applied in order; each in one transaction.
var migrations = []migration{
	{
		name: "0001_init",
		sql: `
CREATE TABLE sessions(
	id TEXT PRIMARY KEY,
	parent_id TEXT,
	title TEXT,
	project_dir TEXT NOT NULL,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL
);
CREATE INDEX sessions_project ON sessions(project_dir, time_updated);
CREATE TABLE messages(
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	role TEXT NOT NULL,
	time_created INTEGER NOT NULL
);
CREATE INDEX messages_session ON messages(session_id);
CREATE TABLE parts(
	id TEXT PRIMARY KEY,
	message_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	type TEXT NOT NULL,
	call_id TEXT,
	data TEXT NOT NULL,
	time_created INTEGER NOT NULL
);
CREATE INDEX parts_session ON parts(session_id);
CREATE INDEX parts_message ON parts(message_id);
`,
	},
	{
		name: "0002_v02_schema",
		sql: `
ALTER TABLE sessions ADD COLUMN parent_session_id TEXT;
ALTER TABLE sessions ADD COLUMN summary_message_id TEXT;
ALTER TABLE sessions ADD COLUMN model TEXT;
ALTER TABLE sessions ADD COLUMN prompt_tokens INTEGER DEFAULT 0;
ALTER TABLE sessions ADD COLUMN completion_tokens INTEGER DEFAULT 0;
ALTER TABLE sessions ADD COLUMN cache_read_tokens INTEGER DEFAULT 0;
ALTER TABLE sessions ADD COLUMN cost REAL DEFAULT 0.0;
ALTER TABLE sessions ADD COLUMN finished_at INTEGER;
ALTER TABLE sessions ADD COLUMN todos_json TEXT;
CREATE INDEX sessions_parent ON sessions(parent_session_id);
CREATE TABLE files(
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	path TEXT NOT NULL,
	content TEXT NOT NULL,
	version TEXT NOT NULL,
	time_created INTEGER NOT NULL,
	UNIQUE(path, session_id, version)
);
CREATE INDEX files_session ON files(session_id, path);
`,
	},
	{
		name: "0003_last_input_tokens",
		sql: `
ALTER TABLE sessions ADD COLUMN last_input_tokens INTEGER DEFAULT 0;
`,
	},
}
