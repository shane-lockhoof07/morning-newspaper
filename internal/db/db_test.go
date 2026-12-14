package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMigrationsApplyOnceAndInOrder(t *testing.T) {
	ctx := context.Background()
	conn, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ms, err := Migrations()
	if err != nil || len(ms) == 0 {
		t.Fatal(err)
	}
	if applied, err := MigrateTo(ctx, conn, 1); err != nil || len(applied) != 1 {
		t.Fatalf("%v %v", applied, err)
	}
	if v, _ := Version(ctx, conn); v != 1 {
		t.Fatalf("version %d", v)
	}
	if _, err := Migrate(ctx, conn); err != nil {
		t.Fatal(err)
	}
	again, err := Migrate(ctx, conn)
	if err != nil || len(again) != 0 {
		t.Fatalf("second run applied %v (%v)", again, err)
	}
	if v, _ := Version(ctx, conn); v != len(ms) {
		t.Fatalf("version %d, want %d", v, len(ms))
	}
	var mode string
	conn.QueryRow("PRAGMA journal_mode").Scan(&mode)
	var fk int
	conn.QueryRow("PRAGMA foreign_keys").Scan(&fk)
	if mode != "wal" || fk != 1 {
		t.Fatalf("journal_mode=%s foreign_keys=%d", mode, fk)
	}
}

// After a failed update the previous version runs on the newer database.
func TestRunsOnADatabaseFromANewerBuild(t *testing.T) {
	ctx := context.Background()
	conn, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	defer conn.Close()
	Migrate(ctx, conn)
	if newer, err := Newer(ctx, conn); newer || err != nil {
		t.Fatal(newer, err)
	}
	conn.Exec(`INSERT INTO schema_migrations VALUES (999, 'future', 'x')`)
	if applied, err := Migrate(ctx, conn); err != nil || len(applied) != 0 {
		t.Fatal(applied, err)
	}
	if newer, err := Newer(ctx, conn); !newer || err != nil {
		t.Fatal(newer, err)
	}
}

func TestSchemaRejectsBadRows(t *testing.T) {
	conn, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	defer conn.Close()
	Migrate(context.Background(), conn)
	if _, err := conn.Exec(`INSERT INTO users (id, username, display_name, password_hash, created_at)
		VALUES ('u', 'u', 'U', 'x', 'x')`); err != nil {
		t.Fatal(err)
	}
	bad := []string{
		`INSERT INTO sources (user_id, kind, name, privacy, created_at) VALUES ('u', 'fax', 'n', 'public', 'x')`,
		`INSERT INTO sources (user_id, kind, name, privacy, created_at) VALUES ('u', 'rss', 'n', 'secret', 'x')`,
		`INSERT INTO sources (user_id, kind, name, privacy, config, created_at) VALUES ('u', 'rss', 'n', 'public', '{', 'x')`,
		`INSERT INTO sources (user_id, kind, name, privacy, created_at) VALUES ('nobody', 'rss', 'n', 'public', 'x')`,
		`INSERT INTO editions (user_id, date, created_at) VALUES ('u', '12/08/2026', 'x')`,
		`INSERT INTO user_prefs (user_id, cloud_mode, updated_at) VALUES ('u', 'sometimes', 'x')`,
		`INSERT INTO topics (user_id, name, weight) VALUES ('u', 'ai', 9)`,
	}
	for _, q := range bad {
		if _, err := conn.Exec(q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}

// Rebuilding sources (0003) must keep ids, items and feedback links, and
// leave foreign keys enforced.
func TestSourcesRebuildKeepsData(t *testing.T) {
	ctx := context.Background()
	conn, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	defer conn.Close()
	if _, err := MigrateTo(ctx, conn, 2); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, username, display_name, password_hash, created_at) VALUES ('u', 'u', 'U', 'x', 'x')`,
		`INSERT INTO sources (id, user_id, kind, name, privacy, created_at) VALUES (7, 'u', 'rss', 'Feed', 'public', 'x')`,
		`INSERT INTO items (source_id, external_id, title, fetched_at) VALUES (7, 'a', 'A story', 'x')`,
		`INSERT INTO feedback (user_id, source_id, headline, kind, created_at) VALUES ('u', 7, 'A story', 'up', 'x')`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	if _, err := Migrate(ctx, conn); err != nil {
		t.Fatal(err)
	}
	var items, fb int
	conn.QueryRow(`SELECT COUNT(*) FROM items WHERE source_id = 7`).Scan(&items)
	conn.QueryRow(`SELECT COUNT(*) FROM feedback WHERE source_id = 7`).Scan(&fb)
	if items != 1 || fb != 1 {
		t.Fatalf("items %d feedback %d", items, fb)
	}
	if _, err := conn.Exec(`INSERT INTO sources (user_id, kind, name, privacy, created_at) VALUES ('u', 'search', 'Archaeology', 'public', 'x')`); err != nil {
		t.Fatal("search kind refused:", err)
	}
	if _, err := conn.Exec(`INSERT INTO items (source_id, external_id, fetched_at) VALUES (999, 'b', 'x')`); err == nil {
		t.Fatal("foreign keys not enforced after the rebuild")
	}
	if _, err := conn.Exec(`DELETE FROM sources WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	conn.QueryRow(`SELECT COUNT(*) FROM items WHERE source_id = 7`).Scan(&items)
	if items != 0 {
		t.Fatal("items not cascaded")
	}
}
