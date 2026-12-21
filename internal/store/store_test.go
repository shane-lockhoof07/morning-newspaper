package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
)

func newStore(t *testing.T, withKey bool) *Store {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := db.Migrate(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	spec := ""
	if withKey {
		spec = "1:" + crypto.NewKey()
	}
	keys, _ := crypto.Parse(spec)
	return &Store{DB: conn, Keys: keys}
}

func TestFirstUserIsAlwaysAdmin(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	a, err := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateUser(ctx, "bob", "Bob", "correct horse battery", false)
	ua, _ := s.UserByID(ctx, a)
	ub, _ := s.UserByID(ctx, b)
	if !ua.IsAdmin || ub.IsAdmin || ua.DisplayName != "alice" {
		t.Fatalf("alice=%+v bob=%+v", ua, ub)
	}
	if _, err := s.CreateUser(ctx, "ALICE", "", "correct horse battery", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate (case-insensitive) username: %v", err)
	}
	if _, err := s.CreateUser(ctx, "carol", "", "short", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("weak password: %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	id, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	if got, ok, _ := s.Authenticate(ctx, "alice", "correct horse battery"); !ok || got != id {
		t.Fatal("right password refused")
	}
	if _, ok, _ := s.Authenticate(ctx, "alice", "wrong password!!"); ok {
		t.Fatal("wrong password accepted")
	}
	if _, ok, _ := s.Authenticate(ctx, "nobody", "correct horse battery"); ok {
		t.Fatal("unknown user accepted")
	}
}

func TestSourcesAreScopedToTheirOwner(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	a, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	b, _ := s.CreateUser(ctx, "bob", "", "correct horse battery", false)
	id, err := s.AddSource(ctx, a, SourceInput{Kind: "rss", Config: map[string]string{"url": "https://example.com/feed"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSource(ctx, b, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob deleted alice's source: %v", err)
	}
	if err := s.SetSourceEnabled(ctx, b, id, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob paused alice's source: %v", err)
	}
	if list, _ := s.Sources(ctx, b); len(list) != 0 {
		t.Fatal("bob sees alice's source")
	}
	if list, _ := s.Sources(ctx, a); len(list) != 1 || list[0].Name != "News feed" || list[0].Privacy != "public" {
		t.Fatalf("alice's sources: %+v", list)
	}
}

func TestSourceValidation(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	bad := []SourceInput{
		{Kind: "fax"},
		{Kind: "rss", Config: map[string]string{"url": "ftp://example.com/feed"}},
		{Kind: "rss", Config: map[string]string{"url": "https://user:pw@example.com/feed"}},
		{Kind: "weather", Config: map[string]string{"latitude": "91", "longitude": "0"}},
		{Kind: "weather", Config: map[string]string{"latitude": "x", "longitude": "0"}},
		{Kind: "gmail"},
	}
	for _, in := range bad {
		if _, err := s.AddSource(ctx, u, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v accepted (%v)", in, err)
		}
	}
}

func TestWorkoutSourceIsPrivateAndItsTokenSealed(t *testing.T) {
	s, ctx := newStore(t, true), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	id, err := s.AddSource(ctx, u, SourceInput{Kind: "workout", Config: map[string]string{"url": "http://workouts.local/api/"},
		Secrets: map[string]string{"token": "s3cret-token-value"}})
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	s.DB.QueryRow(`SELECT config FROM sources WHERE id = ?`, id).Scan(&raw)
	if strings.Contains(raw, "s3cret") {
		t.Fatal("token stored in the clear")
	}
	list, _ := s.Sources(ctx, u)
	if list[0].Privacy != "private" || !list[0].HasSecret("token") || list[0].Config["url"] != "http://workouts.local/api" {
		t.Fatalf("%+v", list[0])
	}
	if tok, err := s.SourceSecret(ctx, u, id, "token"); err != nil || tok != "s3cret-token-value" {
		t.Fatalf("open: %q %v", tok, err)
	}
	other, _ := s.CreateUser(ctx, "bob", "", "correct horse battery", false)
	if _, err := s.SourceSecret(ctx, other, id, "token"); !errors.Is(err, ErrNotFound) {
		t.Fatal("bob read alice's token")
	}
	// A sealed value moved to another row must not decrypt there.
	id2, _ := s.AddSource(ctx, u, SourceInput{Kind: "workout", Config: map[string]string{"url": "http://x.local"}})
	s.DB.Exec(`UPDATE sources SET config = (SELECT config FROM sources WHERE id = ?) WHERE id = ?`, id, id2)
	if _, err := s.SourceSecret(ctx, u, id2, "token"); err == nil {
		t.Fatal("a copied ciphertext decrypted in another row")
	}
}

func TestSecretsNeedAMasterKey(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	_, err := s.AddSource(ctx, u, SourceInput{Kind: "workout", Config: map[string]string{"url": "http://x.local"},
		Secrets: map[string]string{"token": "abc"}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
	if list, _ := s.Sources(ctx, u); len(list) != 0 {
		t.Fatal("source saved without its token")
	}
}

func TestPrefsValidation(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	p, _ := s.Prefs(ctx, u)
	if p.CloudMode != "off" || p.Timezone != "UTC" {
		t.Fatalf("defaults: %+v", p)
	}
	for _, bad := range []Prefs{{CloudMode: "maybe", Timezone: "UTC"}, {CloudMode: "off", Timezone: "Mars/Olympus"},
		{CloudMode: "off", Timezone: "Local"}} {
		if err := s.SavePrefs(ctx, u, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v accepted", bad)
		}
	}
	if err := s.SavePrefs(ctx, u, Prefs{Profile: " AI news ", CloudMode: "public", Timezone: "America/Denver"}); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Prefs(ctx, u)
	if p.Profile != "AI news" || p.CloudMode != "public" {
		t.Fatalf("%+v", p)
	}
}

func TestAISettingsKeepAndClearTheKey(t *testing.T) {
	s, ctx := newStore(t, true), context.Background()
	in := AISettings{LocalURL: "http://192.168.1.50:11434/v1/", LocalModel: "m", CloudProvider: "anthropic"}
	if err := s.SaveAISettings(ctx, in, "sk-ant-abcdefgh1234", false); err != nil {
		t.Fatal(err)
	}
	a, _ := s.AISettings(ctx)
	if a.LocalURL != "http://192.168.1.50:11434/v1" || a.CloudKeyLast4 != "1234" || !a.CloudConfigured() {
		t.Fatalf("%+v", a)
	}
	if err := s.SaveAISettings(ctx, in, "", false); err != nil { // blank keeps it
		t.Fatal(err)
	}
	if k, _ := s.CloudKey(ctx); k != "sk-ant-abcdefgh1234" {
		t.Fatalf("key after a blank save: %q", k)
	}
	s.SaveAISettings(ctx, in, "", true)
	if a, _ := s.AISettings(ctx); a.CloudConfigured() || a.CloudKeyLast4 != "" {
		t.Fatal("key not cleared")
	}
	if err := s.SaveAISettings(ctx, AISettings{CloudProvider: "acme"}, "", false); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown provider accepted")
	}
}

func TestAFeedInAnInterestsSectionGetsItsDescription(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	if _, err := s.AddSource(ctx, u, SourceInput{Kind: "search", Name: "Date Nights",
		Config: map[string]string{"description": "Things to do together"}}); err != nil {
		t.Fatal(err)
	}
	add := func(topic string) int64 {
		id, err := s.AddSource(ctx, u, SourceInput{Kind: "rss", Name: "Feed " + topic,
			Config: map[string]string{"url": "https://e.example/" + topic, "topic": topic}})
		if err != nil {
			t.Fatal(err)
		}
		s.SaveItems(ctx, id, []Item{{ExternalID: topic, Title: "A story", URL: "https://e.example/s/" + topic}})
		return id
	}
	inSection, elsewhere := add("date nights"), add("Science")
	items, err := s.ItemsForEdition(ctx, u, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, it := range items {
		got[it.SourceID] = it.Description
	}
	if got[inSection] != "Things to do together" || got[elsewhere] != "" {
		t.Errorf("%v", got)
	}
}

func TestAnInterestsFeedsLookAsFarBackAsIt(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	interest, err := s.AddSource(ctx, u, SourceInput{Kind: "search", Name: "Date Nights",
		Config: map[string]string{"reach": ReachWeek}})
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.AddSource(ctx, u, SourceInput{Kind: "search", Name: "Herald",
		Config: map[string]string{"site": "herald.example", "topic": "Date Nights", "reach": ReachWeek}})
	if err != nil {
		t.Fatal(err)
	}
	if src, _ := s.SourceByID(ctx, u, site); src.Config["reach"] != "" {
		t.Errorf("a site keeps its own reach: %v", src.Config)
	}
	now := time.Now()
	s.Now = func() time.Time { return now.AddDate(0, 0, -3) }
	add := func(topic string) int64 {
		id, err := s.AddSource(ctx, u, SourceInput{Kind: "rss", Name: "Feed " + topic,
			Config: map[string]string{"url": "https://e.example/" + topic, "topic": topic}})
		if err != nil {
			t.Fatal(err)
		}
		s.SaveItems(ctx, id, []Item{{ExternalID: topic, Title: "A story", URL: "https://e.example/s/" + topic}})
		return id
	}
	inSection, elsewhere := add("date nights"), add("Science")
	s.Now = nil
	for id, want := range map[int64]string{interest: ReachWeek, site: ReachWeek, inSection: ReachWeek, elsewhere: ""} {
		if got, err := s.ReachOf(ctx, id); err != nil || got != want {
			t.Errorf("source %d reaches %q, want %q (%v)", id, got, want, err)
		}
	}
	items, err := s.ItemsForEdition(ctx, u, now.Add(-30*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, it := range items {
		got[it.SourceID] = it.Reach
	}
	if r, ok := got[inSection]; !ok || r != ReachWeek {
		t.Errorf("the interest's feed from 3 days ago: %v", got)
	}
	if _, ok := got[elsewhere]; ok {
		t.Errorf("a news feed from 3 days ago was offered: %v", got)
	}
}

func TestPrintedBefore(t *testing.T) {
	s, ctx := newStore(t, false), context.Background()
	u, _ := s.CreateUser(ctx, "alice", "", "correct horse battery", false)
	src, _ := s.AddSource(ctx, u, SourceInput{Kind: "rss", Name: "Feed", Config: map[string]string{"url": "https://e.example/f"}})
	ids := map[string]int64{}
	for _, date := range []string{"2026-12-01", "2026-12-18", "2026-12-21"} {
		s.SaveItems(ctx, src, []Item{{ExternalID: date, Title: date, URL: "https://e.example/" + date}})
		var id int64
		s.DB.QueryRow(`SELECT id FROM items WHERE external_id = ?`, date).Scan(&id)
		ids[date] = id
		if _, err := s.SaveEdition(ctx, u, date, []SectionInput{{Kind: "news:X", Status: "ok",
			Articles: []ArticleInput{{ItemID: ids[date], SourceID: src, Headline: date}}}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PrintedBefore(ctx, u, "2026-12-21", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[ids["2026-12-18"]] {
		t.Errorf("%v (ids %v)", got, ids)
	}
}
