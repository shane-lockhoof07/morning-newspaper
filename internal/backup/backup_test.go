package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/db"
)

func TestTake(t *testing.T) {
	ctx := context.Background()
	src, dir := filepath.Join(t.TempDir(), "paper.db"), t.TempDir()
	if _, err := Take(ctx, src, dir, "", time.Now()); err == nil {
		t.Fatal("a missing database must fail")
	}
	if _, err := os.Stat(src); err == nil {
		t.Fatal("it made an empty database")
	}
	// The app keeps its connection open, with a change still in the WAL.
	conn, err := db.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := Take(ctx, src, dir, "", time.Now()); err == nil {
		t.Fatal("an empty database is not a backup")
	}
	if _, err := db.MigrateTo(ctx, conn, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO users (id, username, display_name, password_hash, created_at) VALUES ('u', 'u', 'U', 'x', 'x')`); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	take := func(tag string, at time.Time) string {
		t.Helper()
		p, err := Take(ctx, src, dir, tag, at)
		if err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, at, at)
		return filepath.Base(p)
	}
	// The same day again replaces that day's copy.
	for i := range KeepNightly + 3 {
		take("", start.AddDate(0, 0, i))
		take("", start.AddDate(0, 0, i).Add(time.Hour))
	}
	// v1.10 is newer than v1.9, whatever the alphabet says.
	for i, v := range []string{"v1.7.0", "v1.8.0", "v1.9.0", "v1.10.0", "v1.10.0", "v1.11.0", "v1.12.0"} {
		take("pre-"+v, start.Add(time.Duration(i)*time.Minute))
	}
	var nights, pres []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "paper-pre-") {
			pres = append(pres, e.Name())
		} else {
			nights = append(nights, e.Name())
		}
	}
	if len(nights) != KeepNightly || nights[0] != "paper-2026-01-04.db" {
		t.Error(nights)
	}
	if got := strings.Join(pres, " "); len(pres) != KeepPreUpdate || strings.Contains(got, "v1.8.0") || !strings.Contains(got, "v1.9.0") {
		t.Error(pres)
	}
	// The copy has the data, and was not migrated on the way.
	c, err := db.Open(filepath.Join(dir, nights[len(nights)-1]))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var n int
	c.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if v, _ := db.Version(ctx, c); n != 1 || v != 2 {
		t.Errorf("users %d, schema %d", n, v)
	}
	for _, bad := range []string{"v1", "pre-", "pre-../x", "pre-a b"} {
		if _, err := Take(ctx, src, dir, bad, start); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
