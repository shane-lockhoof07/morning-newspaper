// Package backup copies the database while the app keeps running.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"ai-newspaper/internal/db"
)

// How many copies stay. The two kinds never push each other out.
const (
	KeepNightly   = 14
	KeepPreUpdate = 5
)

var (
	preTag  = regexp.MustCompile(`^pre-[A-Za-z0-9.-]+$`)
	nightly = regexp.MustCompile(`^paper-[0-9]{4}-[0-9]{2}-[0-9]{2}\.db$`)
)

// Take writes dir/paper-2026-12-13.db, or paper-<tag>-<time>.db when tag
// names the update it is made for ("pre-v1.2.0"), and removes the oldest of
// that kind.
func Take(ctx context.Context, dbPath, dir, tag string, now time.Time) (string, error) {
	name, keep := "paper-"+now.Format("2006-01-02")+".db", KeepNightly
	mine := nightly.MatchString
	if tag != "" {
		if !preTag.MatchString(tag) {
			return "", fmt.Errorf("bad BACKUP_TAG %q", tag)
		}
		name, keep = "paper-"+tag+"-"+now.Format("20060102T150405")+".db", KeepPreUpdate
		mine = func(n string) bool { return strings.HasPrefix(n, "paper-pre-") && strings.HasSuffix(n, ".db") }
	}
	// Opening a database that isn't there would make an empty one, and its
	// copy would look like a good backup.
	if _, err := os.Stat(dbPath); err != nil {
		return "", err
	}
	conn, err := db.Open(dbPath)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	// Beside it, then renamed: a failed run never leaves half a copy.
	final := filepath.Join(dir, name)
	tmp := final + ".partial"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	defer os.Remove(tmp)
	// VACUUM INTO reads one consistent state; copying the file could catch it
	// in the middle of a write.
	if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return "", fmt.Errorf("snapshot: %w", err)
	}
	// It holds people's calendar and mail summaries.
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	if err := check(ctx, tmp); err != nil {
		return "", fmt.Errorf("the copy is not usable: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return final, prune(dir, mine, keep)
}

func check(ctx context.Context, path string) error {
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return err
	}
	defer conn.Close()
	var result string
	if err := conn.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New(result)
	}
	if v, err := db.Version(ctx, conn); err != nil || v == 0 {
		return fmt.Errorf("no paper database in it (%v)", err)
	}
	return nil
}

func prune(dir string, mine func(string) bool, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type file struct {
		name string
		at   time.Time
	}
	var old []file
	for _, e := range entries {
		if !mine(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		old = append(old, file{e.Name(), info.ModTime()})
	}
	sort.Slice(old, func(i, j int) bool { return old[i].at.After(old[j].at) })
	for _, f := range old[min(keep, len(old)):] {
		if err := os.Remove(filepath.Join(dir, f.name)); err != nil {
			return err
		}
	}
	return nil
}
