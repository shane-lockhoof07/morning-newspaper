// Package db opens the SQLite database and applies versioned migrations.
//
// SQLite: the web process and the nightly job are the only writers, so a
// single file on a local volume replaces a database server. The driver is
// modernc.org/sqlite, pure Go, so builds need no cgo on arm64.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Open returns a pool for the database at path. Every connection gets WAL,
// foreign keys, a busy timeout and synchronous=NORMAL; write transactions
// start with BEGIN IMMEDIATE so two writers queue instead of failing with
// SQLITE_BUSY halfway through.
func Open(dbPath string) (*sql.DB, error) {
	q := []string{
		"_pragma=journal_mode(WAL)",
		"_pragma=foreign_keys(1)",
		"_pragma=busy_timeout(5000)",
		"_pragma=synchronous(NORMAL)",
		"_txlock=immediate",
	}
	conn, err := sql.Open("sqlite", "file:"+dbPath+"?"+strings.Join(q, "&"))
	if err != nil {
		return nil, err
	}
	// One writer at a time is SQLite's rule anyway; a small pool keeps readers
	// concurrent under WAL without piling up blocked writers.
	conn.SetMaxOpenConns(4)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("open %s: %w", dbPath, err)
	}
	return conn, nil
}

// Migration is one numbered schema change.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// Migrations returns the embedded migrations in order.
func Migrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		name := e.Name()
		num, rest, ok := strings.Cut(name, "_")
		if !ok || !strings.HasSuffix(name, ".sql") {
			return nil, fmt.Errorf("bad migration name %q", name)
		}
		v, err := strconv.Atoi(num)
		if err != nil {
			return nil, fmt.Errorf("bad migration number in %q", name)
		}
		body, err := migrationFS.ReadFile(path.Join("migrations", name))
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{Version: v, Name: strings.TrimSuffix(rest, ".sql"), SQL: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, fmt.Errorf("migrations must be numbered 1..n without gaps; found %d at position %d", m.Version, i+1)
		}
	}
	return out, nil
}

// Migrate applies every pending migration. Each runs in its own transaction
// together with its schema_migrations row, so a failure leaves the database at
// the previous version rather than half-changed.
//
// A database from a newer build is left as it is, and this build runs on it:
// that is how a failed update goes back to the version before. So a migration
// must leave the previous release working: add first, and remove or rename in
// a later release. .github/older-version.sh checks it before every release.
func Migrate(ctx context.Context, conn *sql.DB) (applied []string, err error) {
	return MigrateTo(ctx, conn, 0)
}

// MigrateTo applies pending migrations up to and including version target
// (0 = all). Tests use it to build an older schema, so later migrations run
// on that data exactly as they would on any old database.
func MigrateTo(ctx context.Context, conn *sql.DB, target int) ([]string, error) {
	ms, err := Migrations()
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TEXT NOT NULL)`); err != nil {
		return nil, err
	}
	current, err := Version(ctx, conn)
	if err != nil {
		return nil, err
	}
	var applied []string
	for _, m := range ms {
		if m.Version <= current || (target > 0 && m.Version > target) {
			continue
		}
		if err := apply(ctx, conn, m); err != nil {
			return applied, err
		}
		applied = append(applied, fmt.Sprintf("%04d_%s", m.Version, m.Name))
	}
	return applied, nil
}

// fkOffMarker starts a migration that rebuilds a table other tables refer
// to. SQLite's documented procedure: foreign keys off on the connection
// (outside the transaction, where the pragma has no effect), rebuild, check
// that nothing dangles, commit, foreign keys back on.
const fkOffMarker = "-- migrate:foreign-keys-off"

func apply(ctx context.Context, pool *sql.DB, m Migration) error {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	fkOff := strings.HasPrefix(strings.TrimSpace(m.SQL), fkOffMarker)
	if fkOff {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
			return err
		}
		defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return fmt.Errorf("migration %04d_%s: %w", m.Version, m.Name, err)
	}
	if fkOff {
		rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
		if err != nil {
			return err
		}
		bad := rows.Next()
		rows.Close()
		if bad {
			return fmt.Errorf("migration %04d_%s: would leave rows pointing at missing rows", m.Version, m.Name)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, name, applied_at) VALUES (?, ?, ?)`,
		m.Version, m.Name, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return tx.Commit()
}

// Newer reports whether a newer build has changed the database since.
func Newer(ctx context.Context, conn *sql.DB) (bool, error) {
	ms, err := Migrations()
	if err != nil {
		return false, err
	}
	v, err := Version(ctx, conn)
	return v > len(ms), err
}

// Version is the highest applied migration, 0 for a new database.
func Version(ctx context.Context, conn *sql.DB) (int, error) {
	var v sql.NullInt64
	err := conn.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	if err != nil && strings.Contains(err.Error(), "no such table") {
		return 0, nil
	}
	return int(v.Int64), err
}
