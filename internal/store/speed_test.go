package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// plan is how SQLite runs a query, one step to a line.
func plan(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.DB.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, x int
		var step string
		if err := rows.Scan(&id, &parent, &x, &step); err != nil {
			t.Fatal(err)
		}
		out = append(out, step)
	}
	return strings.Join(out, "\n")
}

// Items hold whole stories, so a query that reads all of a source's, or a
// table for every row it deletes, gets slow as the paper gets older.
func TestLookupsUseTheirIndexes(t *testing.T) {
	s := newStore(t, false)
	p := plan(t, s, sourceCols+`WHERE user_id = 'u'`)
	if strings.Count(p, "INDEX items_latest (source_id=?)") < 1 || strings.Contains(p, "TEMP B-TREE") {
		t.Errorf("sources:\n%s", p)
	}
	for _, table := range []string{"articles", "feedback"} { // what ON DELETE SET NULL looks for
		if p := plan(t, s, `SELECT rowid FROM `+table+` WHERE item_id = 1`); !strings.Contains(p, table+"_item") {
			t.Errorf("%s of an item:\n%s", table, p)
		}
	}
	p = plan(t, s, `SELECT i.id FROM items i JOIN sources s ON s.id = i.source_id WHERE s.user_id = 'u' AND s.enabled = 1
		AND i.fetched_at >= CASE WHEN `+reachSQL+` = 'week' THEN 'a' ELSE 'b' END`)
	if !strings.Contains(p, "items_source_fetched (source_id=? AND fetched_at>?)") {
		t.Errorf("a day's items:\n%s", p)
	}
}

// library fills a store with a reader's feeds and 30 days of their stories.
func library(b *testing.B, feeds int) (*Store, string, time.Time) {
	b.Helper()
	ctx := context.Background()
	s := newStore(b, false)
	u, err := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	if err != nil {
		b.Fatal(err)
	}
	body, now := strings.Repeat("words of a story ", 300), time.Now()
	for f := range feeds {
		id, err := s.AddSource(ctx, u, SourceInput{Kind: "rss", Name: fmt.Sprint("Feed ", f), Config: map[string]string{"url": fmt.Sprintf("https://f%d.example/", f)}})
		if err != nil {
			b.Fatal(err)
		}
		for d := range 30 {
			at := now.AddDate(0, 0, -d)
			s.Now = func() time.Time { return at }
			var items []Item
			for i := range 15 {
				items = append(items, Item{ExternalID: fmt.Sprint(d, "-", i), Title: "Story", Body: body, PublishedAt: at})
			}
			if _, err := s.SaveItems(ctx, id, items); err != nil {
				b.Fatal(err)
			}
		}
	}
	return s, u, now
}

func BenchmarkSources(b *testing.B) {
	s, u, _ := library(b, 20)
	for b.Loop() {
		if _, err := s.Sources(context.Background(), u); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkItemsForEdition(b *testing.B) {
	s, u, now := library(b, 20)
	for b.Loop() {
		if items, err := s.ItemsForEdition(context.Background(), u, now.Add(-30*time.Hour)); err != nil || len(items) != 20*15*2 {
			b.Fatal(len(items), err)
		}
	}
}
