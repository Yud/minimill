// Package store implements Minimill's persistence: the run
// event log, the read model, the inbox, step markers and run artifacts, in
// one SQLite file that the engine's DBOS tables share.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver (pure Go)

	contract "github.com/Yud/minimill/internal/contracts/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Options configures a Store.
type Options struct {
	// Path is the SQLite file, normally ~/.minimill/minimill.db.
	Path string
	// RunsDir holds run artifacts, normally ~/.minimill/runs.
	RunsDir string
}

// Store is the SQLite implementation of contract.Store.
type Store struct {
	db        *sql.DB
	artifacts *Artifacts
	read      *readModel
}

var _ contract.Store = (*Store)(nil)

// Open opens (creating if needed) the database and applies migrations.
func Open(ctx context.Context, opts Options) (*Store, error) {
	if opts.Path == "" || opts.RunsDir == "" {
		return nil, errors.New("store: Path and RunsDir are required")
	}
	if err := os.MkdirAll(filepath.Dir(opts.Path), 0o700); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	db, err := sql.Open("sqlite", dsn(opts.Path))
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, artifacts: &Artifacts{root: opts.RunsDir}, read: &readModel{db: db}}, nil
}

// dsn sets the per-connection SQLite settings. Write
// transactions use BEGIN IMMEDIATE, so two writers queue on the busy
// timeout instead of failing when one upgrades its lock.
func dsn(path string) string {
	return "file:" + path +
		"?_pragma=foreign_keys(1)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_txlock=immediate"
}

// DB returns the database handle, for the composition root to give to DBOS
// (Config.SQLiteSystemDB) so both share one file.
func (s *Store) DB() *sql.DB { return s.db }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// ReadModel returns the read side.
func (s *Store) ReadModel() contract.ReadModel { return s.read }

// Artifacts returns the run file store.
func (s *Store) Artifacts() contract.Artifacts { return s.artifacts }

// Tx runs fn in a write transaction.
func (s *Store) Tx(ctx context.Context, fn func(contract.Querier) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	if err := fn(SQLQuerier(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// sqlExecutor is what *sql.DB, *sql.Conn and *sql.Tx have in common.
type sqlExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// SQLQuerier adapts a database/sql transaction (or handle) to
// contract.Querier.
func SQLQuerier(e sqlExecutor) contract.Querier { return sqlQuerier{e} }

type sqlQuerier struct{ e sqlExecutor }

func (q sqlQuerier) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	r, err := q.e.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (q sqlQuerier) Query(ctx context.Context, query string, args ...any) (contract.Rows, error) {
	return q.e.QueryContext(ctx, query, args...)
}

func (q sqlQuerier) QueryRow(ctx context.Context, query string, args ...any) contract.Row {
	return q.e.QueryRowContext(ctx, query, args...)
}

// migrate applies the embedded migrations that haven't been applied yet,
// each in its own transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS minimill_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: migrations table: %w", err)
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		version, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("store: migration %s: name must start with a number", e.Name())
		}
		body, err := migrations.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		if err := applyMigration(ctx, db, version, string(body)); err != nil {
			return fmt.Errorf("store: migration %s: %w", e.Name(), err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, db *sql.DB, version int, body string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM minimill_migrations WHERE version = ?`, version).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO minimill_migrations (version, applied_at) VALUES (?, ?)`, version, ts(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}

// ts formats a time for storage: RFC 3339 in UTC, with nanoseconds, so
// text order is time order.
func ts(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

// nullTS is ts, or NULL for the zero time.
func nullTS(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return ts(t)
}

func parseTS(s sql.NullString) time.Time {
	if !s.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s.String)
	return t
}
