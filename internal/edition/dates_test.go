package edition

import (
	"context"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

func TestDateNotes(t *testing.T) {
	today := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for text, want := range map[string]string{
		"Interview on December 17, 2026, at 7:30 AM CST.": "Thursday, December 17 is 5 days from now",
		"Due Dec. 13th":                   "Sunday, December 13 is tomorrow",
		"12 December at noon":             "Saturday, December 12 is today",
		"Paid 2026-12-11":                 "Friday, December 11 is yesterday",
		"Vote by 1/5/2027":                "Tuesday, January 5 is 24 days from now",
		"Back on January 4":               "Monday, January 4 is 23 days from now", // next year's
		"Dec 17 (17 Dec)":                 "Thursday, December 17 is 5 days from now",
		"In December 2026, maybe 30 days": "",
		"February 30 and 24/7 support":    "",
	} {
		if got := dateNotes(text, today); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestDraftProblems(t *testing.T) {
	bad := briefingAnswer{Body: "Your interview is tomorrow."}
	if p, wrong := draftProblems(bad, "Thursday, December 17 is 5 days from now"); !wrong || len(p) != 1 {
		t.Errorf("wrong day not caught: %v", p)
	}
	if p, _ := draftProblems(bad, "Sunday, December 13 is tomorrow"); len(p) != 0 {
		t.Errorf("a right day was refused: %v", p)
	}
	if p, wrong := draftProblems(briefingAnswer{Body: "A match which aligns with your interest in football."}, ""); wrong || len(p) != 2 {
		t.Errorf("stock phrases: %v %v", p, wrong)
	}
}

func TestWeatherLeadsWithHome(t *testing.T) {
	place := func(name, zone string, high, low float64) map[string]any {
		return map[string]any{"place": name, "timezone": zone, "units": map[string]any{"temperature": "°F"},
			"now":   map[string]any{"temperature": 54.0},
			"today": map[string]any{"high": high, "low": low, "condition": "Overcast", "rain_chance": 10.0}}
	}
	got := weatherLines([]any{place("Austin", "America/Chicago", 71, 49), place("Salt Lake City", "America/Denver", 35.4, 24)}, "America/Denver")
	want := "- Salt Lake City (home): overcast, high 35°F, low 24°F, 10% chance of rain or snow\n" +
		"- Austin: overcast, high 71°F, low 49°F, 10% chance of rain or snow\n"
	if got != want {
		t.Errorf("got\n%s", got)
	}
}

// The front page isn't told the reader's interests, knows when a mailed
// date is, and a draft with the day wrong is sent back, then refused.
func TestBriefingDatesAndVoice(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	day, _ := time.Parse("2006-01-02", date)
	st.SaveEdition(ctx, u, date, []store.SectionInput{
		{Kind: "briefing", NeedsAI: true, Status: "fallback", Content: map[string]any{}},
		{Kind: "mail", Status: "ok", Content: map[string]any{}, Articles: []store.ArticleInput{{SourceName: "Kim", Headline: "Interview",
			Summary: "Your interview is on " + day.AddDate(0, 0, 5).Format("January 2, 2006") + "."}}},
	})
	p, _ := st.Prefs(ctx, u)
	p.Style = "Say what's on tomorrow." // a wish, not a fact: it mustn't excuse a wrong day
	st.SavePrefs(ctx, u, *p)
	local := &fakeModel{provider: "local", reply: `{"headline": "Interview set", "body": "Your interview is tomorrow."}`}
	b := &Builder{Store: st, Now: func() time.Time { return now },
		Models: func(context.Context) (Models, error) { return Models{Local: local}, nil }}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	if len(local.prompts) != 2 || !strings.Contains(local.prompts[1], "nothing you were given happens tomorrow") {
		t.Fatalf("%d prompts", len(local.prompts))
	}
	if p := local.prompts[0]; !strings.Contains(p, "is 5 days from now") || !strings.Contains(p, "Say what's on tomorrow.") || strings.Contains(p, "I like chips.") {
		t.Errorf("briefing prompt:\n%s", p)
	}
	ed, _ := st.EditionByDate(ctx, u, date)
	if s := ed.Sections[0]; s.Status != "failed" || !strings.Contains(s.Error, "date wrong") {
		t.Errorf("briefing %+v", s)
	}
}
