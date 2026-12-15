package edition

import (
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

func TestCalendarSaysWhoseEventItIs(t *testing.T) {
	ev := func(title string, hour int, data map[string]any) store.DigestItem {
		start := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
		d := map[string]any{"start": start.Format(time.RFC3339), "end": start.Add(time.Hour).Format(time.RFC3339)}
		for k, v := range data {
			d[k] = v
		}
		return store.DigestItem{SourceKind: "google_calendar", SourceID: 1, FetchedAt: now, Title: title, Data: d}
	}
	items := []store.DigestItem{
		ev("Dentist", 9, nil),
		ev("Excision Surgery Day!", 10, map[string]any{"owner": "Keara"}),
		ev("Book club", 18, map[string]any{"shared": true, "calendar": "Family"}),
		// The same dinner on her calendar and the reader's: it's the reader's.
		ev("Dinner", 19, map[string]any{"owner": "Keara"}),
		ev("Dinner", 19, nil),
	}
	secs := Personal(items, now)
	if len(secs) != 1 {
		t.Fatalf("%+v", secs)
	}
	got := map[string]map[string]any{}
	for _, e := range secs[0].Content["days"].([]any)[0].(map[string]any)["events"].([]any) {
		m := e.(map[string]any)
		got[m["title"].(string)] = m
	}
	if len(got) != 4 || got["Dentist"]["owner"] != nil || got["Excision Surgery Day!"]["owner"] != "Keara" ||
		got["Dinner"]["owner"] != nil || got["Book club"]["shared"] != true {
		t.Errorf("%+v", got)
	}

	w := &writer{prefs: &store.Prefs{Timezone: now.Location().String()}, date: now.Format("2006-01-02")}
	prompt, _, _ := w.briefingPrompt(&store.Edition{Sections: []store.Section{{Kind: "calendar", Status: "ok", Content: secs[0].Content}}}, true)
	for _, want := range []string{"Excision Surgery Day! [Keara's event, not the reader's]",
		`Book club [on the shared "Family" calendar, not the reader's own]`} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, mine := range []string{"Dentist", "Dinner"} {
		if i := strings.Index(prompt, mine); i < 0 || strings.HasPrefix(prompt[i+len(mine):], " [") {
			t.Errorf("%s is marked as someone else's", mine)
		}
	}
}
