package edition

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/store"
)

var now = time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC) // 06:00 in Denver

func news(id int64, src int64, topic, title string, age time.Duration) store.DigestItem {
	return store.DigestItem{ID: id, SourceID: src, SourceKind: "rss", SourceName: fmt.Sprint("Feed ", src), Topic: topic,
		Title: title, Body: "Summary of " + title, URL: "https://example.com/" + fmt.Sprint(id),
		PublishedAt: now.Add(-age), FetchedAt: now}
}

func kinds(secs []store.SectionInput) []string {
	var out []string
	for _, s := range secs {
		out = append(out, fmt.Sprintf("%s(%d)", s.Kind, len(s.Articles)))
	}
	return out
}

func TestPlainGroupsWeighsAndDedupes(t *testing.T) {
	var items []store.DigestItem
	id := int64(0)
	add := func(src int64, topic string, n int) {
		for i := 0; i < n; i++ {
			id++
			items = append(items, news(id, src, topic, fmt.Sprintf("%s story %d", topic, i), time.Duration(i)*time.Hour))
		}
	}
	add(1, "Technology", 20)
	add(2, "Science", 20)
	add(3, "Celebrities", 5)
	add(4, "", 4)
	add(5, "Local", 3)
	// The same story from a second feed, punctuation aside, is printed once.
	items = append(items, news(100, 6, "Science", "science story 0!", 0))
	// Too old to print.
	items = append(items, news(101, 5, "Local", "Last week's council vote", 40*time.Hour))
	// Weather: only the newest forecast per source.
	items = append([]store.DigestItem{
		{ID: 200, SourceID: 9, SourceKind: "weather", Data: map[string]any{"place": "Home", "v": "new"}},
		{ID: 199, SourceID: 9, SourceKind: "weather", Data: map[string]any{"place": "Home", "v": "old"}},
	}, items...)

	topics := []store.Topic{{Name: "technology", Weight: 2}, {Name: "Science", Weight: 1}, {Name: "Celebrities", Weight: 0}, {Name: "Local", Weight: 0.5}}
	secs := Plain(items, topics, now)
	if secs[0].Kind != "briefing" || !secs[0].NeedsAI || secs[0].Status != "fallback" {
		t.Fatalf("front page first: %+v", secs[0])
	}
	if c := secs[2].Content; c["limit"] != 10 || len(c["candidates"].([]int64)) < 10 {
		t.Errorf("technology candidates: %v", c)
	}
	secs = secs[1:]
	got := strings.Join(kinds(secs), " ")
	want := "weather(0) news:Technology(10) news:Science(5) news:News(4) news:Local(3)"
	if got != want {
		t.Fatalf("sections\n got %s\nwant %s", got, want)
	}
	if places := secs[0].Content["places"].([]any); len(places) != 1 || places[0].(map[string]any)["v"] != "new" {
		t.Errorf("weather %v", secs[0].Content)
	}
	for _, a := range secs[2].Articles {
		if a.SourceID == 6 {
			t.Error("duplicate story printed")
		}
	}
	for _, s := range secs[1:] {
		if !s.NeedsAI || s.Status != "fallback" || s.Provider != "none" {
			t.Errorf("%s: needs_ai=%v status=%s", s.Kind, s.NeedsAI, s.Status)
		}
		if s.Articles[0].Headline == "" || s.Articles[0].URL == "" || s.Articles[0].Summary == "" {
			t.Errorf("%s: article %+v", s.Kind, s.Articles[0])
		}
	}
	if secs[1].Articles[0].Headline != "Technology story 0" {
		t.Errorf("newest first: %q", secs[1].Articles[0].Headline)
	}
}

func TestPlainWithNothing(t *testing.T) {
	if secs := Plain(nil, nil, now); len(secs) != 0 {
		t.Fatalf("%v", kinds(secs))
	}
}

func TestShorten(t *testing.T) {
	if got := Shorten("short", 10); got != "short" {
		t.Error(got)
	}
	if got := Shorten("one two three four five", 12); got != "one two…" {
		t.Errorf("%q", got)
	}
	if got := Shorten("ééééééééé", 5); !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "éé") {
		t.Errorf("cut inside a rune: %q", got)
	}
}

func TestBuildTodayUsesTheReadersDateAndKeepsFeedbackOnRebuild(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db.Migrate(context.Background(), conn)
	keys, _ := crypto.Parse("")
	st := &store.Store{DB: conn, Keys: keys, Now: func() time.Time { return now }}
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "alice", "", "correct horse battery", false)
	st.SavePrefs(ctx, u, store.Prefs{CloudMode: "off", Timezone: "America/Denver"})
	src, _ := st.AddSource(ctx, u, store.SourceInput{Kind: "rss", Name: "Feed", Config: map[string]string{"url": "https://e.example/f", "topic": "Tech"}})
	st.SaveItems(ctx, src, []store.Item{{ExternalID: "1", Title: "Chips get faster", URL: "https://e.example/1", PublishedAt: now.Add(-time.Hour)}})

	b := &Builder{Store: st, Now: func() time.Time { return now }}
	date, err := b.BuildToday(ctx, u)
	if err != nil || date != "2026-12-09" {
		t.Fatalf("%q %v", date, err)
	}
	e, err := st.EditionByDate(ctx, u, date)
	if err != nil || len(e.Sections) != 2 || e.Status != "partial" {
		t.Fatalf("%+v %v", e, err)
	}
	art := e.Sections[1].Articles[0]
	if _, err := st.RecordFeedback(ctx, u, art.ID, "up"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.BuildToday(ctx, u); err != nil { // remake the same day
		t.Fatal(err)
	}
	var n int
	var headline string
	conn.QueryRow(`SELECT COUNT(*), MAX(headline) FROM feedback WHERE user_id = ? AND kind = 'up'`, u).Scan(&n, &headline)
	if n != 1 || headline != "Chips get faster" {
		t.Fatalf("feedback after rebuild: %d %q", n, headline)
	}
	if dates, _ := st.EditionDates(ctx, u, 10); len(dates) != 1 {
		t.Fatalf("rebuild made a second edition: %v", dates)
	}
}
