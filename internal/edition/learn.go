package edition

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/store"
)

// How learning works.
//
// Ratings shape the paper three ways, each simple enough to explain:
//  1. Taste scores per source and per topic: a time-weighted count of likes
//     minus dislikes (half-life 30 days). Shown in Preferences.
//  2. If an embedding model is set up, each candidate story is compared with
//     the stories the reader liked and disliked: closer to liked ones ranks
//     higher. This decides which candidates the AI gets to choose from.
//  3. Once a week the model rewrites a short "what I've learned" note from
//     the ratings. The reader can edit it; lines starting with * are kept.

// HalfLife is how fast an old rating fades.
const HalfLife = 30 * 24 * time.Hour

// Embedder turns texts into vectors.
type Embedder interface {
	Embed(ctx context.Context, model string, texts []string) ([][]float32, error)
}

// Taste is what the ratings say: scores per source and topic (positive is
// liked), and the liked and disliked stories.
type Taste struct {
	Sources  map[string]float64 // by source name
	Topics   map[string]float64 // by topic, lower case
	Liked    []store.Signal
	Disliked []store.Signal
}

// TasteFrom scores ratings with time decay.
func TasteFrom(signals []store.Signal, now time.Time) Taste {
	t := Taste{Sources: map[string]float64{}, Topics: map[string]float64{}}
	for _, s := range signals {
		w := math.Exp2(-now.Sub(s.At).Hours() / HalfLife.Hours())
		if !s.Up {
			w = -w
			t.Disliked = append(t.Disliked, s)
		} else {
			t.Liked = append(t.Liked, s)
		}
		if s.SourceName != "" {
			t.Sources[s.SourceName] += w
		}
		if s.Topic != "" {
			t.Topics[strings.ToLower(s.Topic)] += w
		}
	}
	return t
}

// Leaning is one line of what the scores show, for Preferences.
type Leaning struct {
	Name  string
	Kind  string // "source" or "topic"
	Score float64
}

// Leanings lists the clearest likes and dislikes, strongest first.
func (t Taste) Leanings() (likes, dislikes []Leaning) {
	add := func(m map[string]float64, kind string) {
		for k, v := range m {
			l := Leaning{Name: k, Kind: kind, Score: v}
			switch {
			case v >= 1.5:
				likes = append(likes, l)
			case v <= -1.5:
				dislikes = append(dislikes, l)
			}
		}
	}
	add(t.Sources, "source")
	add(t.Topics, "topic")
	sort.Slice(likes, func(i, j int) bool { return likes[i].Score > likes[j].Score })
	sort.Slice(dislikes, func(i, j int) bool { return dislikes[i].Score < dislikes[j].Score })
	return likes, dislikes
}

func storyText(title, body string) string {
	return strings.TrimSpace(title + ". " + Shorten(body, 400))
}

// rank orders candidates by how well they fit the reader, best first:
// closeness to liked stories (when embeddings are available), the taste
// scores of their source and topic, and freshness. It never fails: without
// embeddings it ranks by scores and freshness only.
func (w *writer) rank(ctx context.Context, cands []store.DigestItem) []store.DigestItem {
	now := w.b.now()
	taste := w.taste
	score := make([]float64, len(cands))
	for i, c := range cands {
		age := now.Sub(c.PublishedAt).Hours()
		if c.PublishedAt.IsZero() {
			age = now.Sub(c.FetchedAt).Hours()
		}
		score[i] = -0.15 * math.Min(age/24, 2) // a day old costs a little
		score[i] += 0.2 * math.Tanh(taste.Sources[publisher(c)]/3)
		score[i] += 0.2 * math.Tanh(taste.Topics[strings.ToLower(c.Topic)]/3)
	}
	if sim, err := w.similarity(ctx, cands); err != nil {
		w.b.log().Info("ranking without embeddings", "err", err)
	} else {
		for i := range score {
			score[i] += sim[i]
		}
	}
	idx := make([]int, len(cands))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return score[idx[a]] > score[idx[b]] })
	out := make([]store.DigestItem, len(cands))
	for i, j := range idx {
		out[i] = cands[j]
	}
	return out
}

// similarity is, per candidate, its closeness to the liked stories minus
// its closeness to the disliked ones (cosine, weighted by recency).
func (w *writer) similarity(ctx context.Context, cands []store.DigestItem) ([]float64, error) {
	if w.embedder == nil || w.embedModel == "" {
		return nil, errors.New("no embedding model set up")
	}
	// What the reader asked of the section counts as a story they liked,
	// so it ranks the section even before they've rated much.
	asked := ""
	for _, c := range cands {
		if asked = strings.TrimSpace(c.Description); asked != "" {
			break
		}
	}
	if len(w.taste.Liked)+len(w.taste.Disliked) < 3 && asked == "" {
		return nil, errors.New("fewer than 3 ratings")
	}
	var liked, disliked []string
	if asked != "" {
		liked = append(liked, asked)
	}
	for i, s := range w.taste.Liked {
		if i < 60 {
			liked = append(liked, s.Headline)
		}
	}
	for i, s := range w.taste.Disliked {
		if i < 60 {
			disliked = append(disliked, s.Headline)
		}
	}
	var texts []string
	for _, c := range cands {
		texts = append(texts, c.Title)
	}
	all := append(append(append([]string{}, texts...), liked...), disliked...)
	vecs, err := w.embed(ctx, all)
	if err != nil {
		return nil, err
	}
	cv, lv, dv := vecs[:len(texts)], vecs[len(texts):len(texts)+len(liked)], vecs[len(texts)+len(liked):]
	out := make([]float64, len(cands))
	for i, v := range cv {
		out[i] = meanCos(v, lv) - meanCos(v, dv)
	}
	return out, nil
}

// meanCos is the average of the 5 highest similarities: a story only has
// to resemble a few liked stories, not all of them.
func meanCos(v []float32, set [][]float32) float64 {
	if len(set) == 0 {
		return 0
	}
	var sims []float64
	for _, u := range set {
		sims = append(sims, cosine(v, u))
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(sims)))
	n := min(5, len(sims))
	sum := 0.0
	for _, s := range sims[:n] {
		sum += s
	}
	return sum / float64(n)
}

func cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// embed returns vectors for texts, from the cache where possible.
func (w *writer) embed(ctx context.Context, texts []string) ([][]float32, error) {
	vecs, err := w.b.Store.Embeddings(ctx, w.embedModel, texts)
	if err != nil {
		return nil, err
	}
	var missing []string
	var at []int
	for i, v := range vecs {
		if v == nil {
			missing = append(missing, texts[i])
			at = append(at, i)
		}
	}
	if _, queued := w.embedder.(*ai.Queued); queued && len(missing) > 0 &&
		(w.opt.Provider == Cloud || w.localErr != nil || w.embedOff) {
		// Ranking can do without: don't hold the paper up for the queue.
		return nil, errors.New("some stories have no saved embedding, and the queue isn't used for them now")
	}
	for start := 0; start < len(missing); start += 64 {
		end := min(start+64, len(missing))
		var got [][]float32
		ref := "paper:" + w.userID + ":" + w.date + ":rank"
		var err error
		if q, ok := w.embedder.(*ai.Queued); ok {
			// model-hub logs a queued call as a job by itself.
			job := *q
			wait, total := w.queueLimits(ctx)
			job.Ref, job.MaxWait = ref, wait
			ectx, cancel := context.WithTimeout(ctx, total)
			got, err = job.Embed(ectx, w.embedModel, missing[start:end])
			cancel()
			if !w.queueResult(ctx, err) && err != nil {
				w.embedOff = true // the writing model may still work
			}
		} else {
			err = w.b.Hub.Track(ctx, ref, "embed", "ollama", w.embedModel, jobReason, func() error {
				ectx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				defer cancel()
				var err error
				got, err = w.embedder.Embed(ectx, w.embedModel, missing[start:end])
				return err
			})
		}
		if err != nil {
			return nil, err
		}
		for k, v := range got {
			i := at[start+k]
			vecs[i] = v
			w.b.Store.SaveEmbedding(ctx, w.embedModel, texts[i], v)
		}
	}
	return vecs, nil
}

// ------------------------------------------------------------ learned note --

var noteSchema = map[string]any{
	"type":       "object",
	"properties": map[string]any{"note": map[string]any{"type": "string"}},
	"required":   []string{"note"},
}

// LearnEvery is how often the learned note is rewritten.
const LearnEvery = 7 * 24 * time.Hour

// LearnDue reports whether the reader's note should be rewritten: a week
// since the last time (or never), and at least 5 ratings since then.
func (b *Builder) LearnDue(ctx context.Context, userID string) (bool, error) {
	l, err := b.Store.Learned(ctx, userID)
	if err != nil {
		return false, err
	}
	if !l.At.IsZero() && b.now().Sub(l.At) < LearnEvery {
		return false, nil
	}
	sig, err := b.Store.Signals(ctx, userID, l.At)
	return len(sig) >= 5, err
}

// Learn rewrites the reader's "what I've learned about you" note from
// their ratings. Ratings are of news stories only, so it may go to the cloud
// model when the reader allows public items there. Of opt it uses Provider,
// QueueWait and Run.
func (b *Builder) Learn(ctx context.Context, userID string, opt WriteOptions) error {
	m, err := b.models(ctx)
	if err != nil {
		return err
	}
	prefs, err := b.Store.Prefs(ctx, userID)
	if err != nil {
		return err
	}
	l, err := b.Store.Learned(ctx, userID)
	if err != nil {
		return err
	}
	signals, err := b.Store.Signals(ctx, userID, b.now().AddDate(0, 0, -120))
	if err != nil {
		return err
	}
	if len(signals) == 0 {
		return errors.New("there are no ratings to learn from yet")
	}
	taste := TasteFrom(signals, b.now())
	var p strings.Builder
	if s := strings.TrimSpace(prefs.Profile); s != "" {
		fmt.Fprintf(&p, "What the reader says they want, in their words: %s\n\n", s)
	}
	p.WriteString("The reader's ratings of stories in their paper, newest first (+ liked, - didn't want):\n")
	for i, s := range signals {
		if i == 80 {
			break
		}
		mark := "+"
		if !s.Up {
			mark = "-"
		}
		fmt.Fprintf(&p, "%s %s (%s; %s)\n", mark, s.Headline, s.Topic, s.SourceName)
	}
	likes, dislikes := taste.Leanings()
	for _, x := range likes {
		fmt.Fprintf(&p, "Tends to like %s: %s\n", x.Kind, x.Name)
	}
	for _, x := range dislikes {
		fmt.Fprintf(&p, "Tends to dislike %s: %s\n", x.Kind, x.Name)
	}
	if strings.TrimSpace(l.Note) != "" {
		fmt.Fprintf(&p, "\nThe current note:\n%s\n", l.Note)
		if l.Edited() {
			p.WriteString("The reader edited this note themselves: keep what they wrote and only add or refine.\n")
		}
	}
	p.WriteString(`
Write "note": what this reader's ratings show about their taste in news, as 3 to 8 short lines, each
starting with "- ". Be specific (subjects, kinds of story, sources, tone), and only claim what the ratings
show. This note guides the editor who picks their stories. Keep every line that starts with "*" exactly
as it is. No introduction.`)
	w := &writer{b: b, userID: userID, prefs: prefs, models: m, opt: opt}
	if w.opt.Provider == "" {
		w.opt.Provider = Auto
	}
	if m.Local == nil {
		w.localErr = errors.New("no local model is set up")
	} else if w.opt.Provider != Cloud {
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		w.localErr = m.Local.WaitUntilUp(wctx, 10*time.Second)
		cancel()
	}
	var ans struct {
		Note string `json:"note"`
	}
	_, err = w.generate(ctx, "learned-note:"+userID, "learn", false, ai.Request{System: "You help an editor understand one reader's taste.", Prompt: p.String(),
		Schema: noteSchema, MaxTokens: 800}, func(reply string) error {
		if err := ai.DecodeJSON(reply, &ans); err != nil {
			return err
		}
		if strings.TrimSpace(ans.Note) == "" {
			return errors.New("the model wrote an empty note")
		}
		return nil
	})
	if err != nil {
		return err
	}
	note := strings.TrimSpace(ans.Note)
	// The reader's pinned lines survive whatever the model did.
	for _, line := range strings.Split(l.Note, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "*") && !strings.Contains(note, t) {
			note = t + "\n" + note
		}
	}
	return b.Store.SaveLearned(ctx, userID, note)
}

func (b *Builder) models(ctx context.Context) (Models, error) {
	if b.Models != nil {
		return b.Models(ctx)
	}
	return LoadModels(ctx, b.Store, b.Hub)
}
