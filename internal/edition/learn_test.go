package edition

import (
	"context"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

func TestTasteDecaysAndLeans(t *testing.T) {
	sig := []store.Signal{
		{Headline: "a", Topic: "Science", SourceName: "Ars", Up: true, At: now},
		{Headline: "b", Topic: "Science", SourceName: "Ars", Up: true, At: now.Add(-time.Hour)},
		{Headline: "c", Topic: "Science", SourceName: "Ars", Up: true, At: now.Add(-HalfLife)},
		{Headline: "d", Topic: "Celebs", SourceName: "Gossip", Up: false, At: now},
		{Headline: "e", Topic: "Celebs", SourceName: "Gossip", Up: false, At: now},
	}
	ta := TasteFrom(sig, now)
	if s := ta.Sources["Ars"]; s < 2.49 || s > 2.51 {
		t.Errorf("Ars %.3f, want about 2.5 (the month-old like counts half)", s)
	}
	likes, dislikes := ta.Leanings()
	if len(likes) != 2 || len(dislikes) != 2 || dislikes[0].Score > -1.9 {
		t.Errorf("likes %v dislikes %v", likes, dislikes)
	}
}

// fakeEmbed puts texts about digs on one axis and celebrity stories on another.
type fakeEmbed struct{ calls int }

func (f *fakeEmbed) Embed(_ context.Context, _ string, texts []string) ([][]float32, error) {
	f.calls++
	var out [][]float32
	for _, t := range texts {
		l := strings.ToLower(t)
		switch {
		case strings.Contains(l, "dig") || strings.Contains(l, "tomb"):
			out = append(out, []float32{1, 0, 0})
		case strings.Contains(l, "star") || strings.Contains(l, "celebrity"):
			out = append(out, []float32{0, 1, 0})
		default:
			out = append(out, []float32{0, 0, 1})
		}
	}
	return out, nil
}

func TestRankPrefersWhatTheReaderLiked(t *testing.T) {
	st, u, _ := writeEnv(t, "off")
	ctx := context.Background()
	b := &Builder{Store: st, Now: func() time.Time { return now }}
	emb := &fakeEmbed{}
	w := &writer{b: b, userID: u, embedder: emb, embedModel: "fake-embed",
		taste: TasteFrom([]store.Signal{
			{Headline: "Roman tomb found", Up: true, At: now},
			{Headline: "New dig in Peru", Up: true, At: now},
			{Headline: "Film star's divorce", Up: false, At: now},
		}, now)}
	cands := []store.DigestItem{
		{ID: 1, Title: "Celebrity wedding photos", PublishedAt: now},
		{ID: 2, Title: "Markets steady", PublishedAt: now},
		{ID: 3, Title: "Bronze Age dig reveals workshop", PublishedAt: now.Add(-20 * time.Hour)},
	}
	got := w.rank(ctx, cands)
	if got[0].ID != 3 || got[2].ID != 1 {
		t.Errorf("order %d %d %d", got[0].ID, got[1].ID, got[2].ID)
	}
	// Vectors are cached: ranking again embeds nothing new.
	calls := emb.calls
	w.rank(ctx, cands)
	if emb.calls != calls {
		t.Errorf("embedded again: %d calls", emb.calls-calls)
	}
	// Without embeddings it still ranks, by freshness.
	w.embedder = nil
	if got := w.rank(ctx, cands); got[2].ID != 3 {
		t.Errorf("without embeddings the old story should be last, got %d", got[2].ID)
	}
}

func TestLearnWritesNoteKeepsPinnedLines(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	ed, _ := st.EditionByDate(ctx, u, date)
	var arts []store.Article
	for _, s := range ed.Sections {
		arts = append(arts, s.Articles...)
	}
	b := &Builder{Store: st, Now: func() time.Time { return now }}
	if due, _ := b.LearnDue(ctx, u); due {
		t.Fatal("due without ratings")
	}
	// The reader pinned a line of their own.
	p, _ := st.Prefs(ctx, u)
	p.LearnedNote = "* Never sports"
	st.SavePrefs(ctx, u, *p)
	for i, a := range arts {
		kind := "up"
		if i%2 == 1 {
			kind = "down"
		}
		st.RecordFeedback(ctx, u, a.ID, kind)
	}
	// Two more ratings to reach five.
	st.RecordFeedback(ctx, u, arts[0].ID, "down")
	st.RecordFeedback(ctx, u, arts[0].ID, "up")
	sig, _ := st.Signals(ctx, u, time.Time{})
	if len(sig) != len(arts) {
		t.Fatalf("signals %d, want one per story (%d)", len(sig), len(arts))
	}
	if due, _ := b.LearnDue(ctx, u); due != (len(arts) >= 5) {
		t.Errorf("due=%v with %d ratings", due, len(arts))
	}
	local := &fakeModel{provider: "local"}
	b.Models = func(context.Context) (Models, error) { return Models{Local: local}, nil }
	if err := b.Learn(ctx, u, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	l, _ := st.Learned(ctx, u)
	if !strings.HasPrefix(l.Note, "* Never sports\n") || !strings.Contains(l.Note, "Likes archaeology") || l.Edited() || l.At.IsZero() {
		t.Errorf("note %+v", l)
	}
	if p := local.prompts[0]; !strings.Contains(p, "edited this note themselves") || !strings.Contains(p, "+ Chip story") {
		t.Errorf("prompt:\n%s", p)
	}
	if due, _ := b.LearnDue(ctx, u); due {
		t.Error("due again straight away")
	}
}
