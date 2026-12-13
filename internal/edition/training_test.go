package edition

import (
	"strings"
	"testing"

	"ai-newspaper/internal/store"
)

func TestTrainingIsTodaysPlanAndStaysOutOfPrompts(t *testing.T) {
	plan := func(date string, sessions ...any) store.DigestItem {
		return store.DigestItem{SourceKind: "workout", FetchedAt: now, Data: map[string]any{"date": date, "sessions": sessions}}
	}
	run := map[string]any{"title": "Tempo run", "start": "18:05", "minutes": 90.0, "distance": "9.0 mi", "steps": []any{"Warm up"}}

	if secs := Personal([]store.DigestItem{plan("2026-12-08", run)}, now); len(secs) != 0 {
		t.Errorf("yesterday's plan was printed: %+v", secs)
	}
	secs := Personal([]store.DigestItem{plan("2026-12-09")}, now)
	if len(secs) != 1 || len(secs[0].Content["sessions"].([]any)) != 0 {
		t.Errorf("a day with nothing planned: %+v", secs)
	}
	secs = Personal([]store.DigestItem{plan("2026-12-09", run)}, now)
	if len(secs) != 1 || secs[0].Kind != "training" || secs[0].NeedsAI {
		t.Fatalf("%+v", secs)
	}
	s := secs[0].Content["sessions"].([]any)[0].(map[string]any)
	if s["time"] != "6:05 PM" || s["details"] != "1 h 30 min · 9.0 mi" {
		t.Errorf("%+v", s)
	}

	w := &writer{prefs: &store.Prefs{Timezone: "America/Denver"}, date: "2026-12-09"}
	prompt, private, found := w.briefingPrompt(&store.Edition{Sections: []store.Section{{Kind: "training", Status: "ok", Content: secs[0].Content}}}, true)
	if private || found || strings.Contains(prompt, "Tempo") {
		t.Error("the training plan reached the front-page prompt")
	}
}
