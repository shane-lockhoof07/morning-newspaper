// Package edition puts a user's paper together from collected items.
//
// Plain builds the edition without any AI: headlines and summaries as the
// sources published them, grouped by topic and limited by the reader's topic
// weights. It is the paper when no model is set up, and the fallback when the
// model is unavailable; the AI pipeline later rewrites the sections that are
// marked as needing AI.
package edition

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"ai-newspaper/internal/modelhub"
	"ai-newspaper/internal/store"
)

// Window is how far back an edition reaches for news.
const Window = 30 * time.Hour

// GeneralTopic holds news from feeds without a topic.
const GeneralTopic = "News"

// storiesFor is how many stories a topic gets for its weight:
// Less 3, Normal 5, More 10, Lots 15. Never (0) gets none.
func storiesFor(weight float64) int {
	if weight <= 0 {
		return 0
	}
	return max(2, min(15, int(math.Round(5*weight))))
}

// Plain builds the sections of an edition from items, newest first.
func Plain(items []store.DigestItem, topics []store.Topic, now time.Time) []store.SectionInput {
	weights := map[string]float64{}
	for _, t := range topics {
		weights[strings.ToLower(t.Name)] = t.Weight
	}
	weightOf := func(topic string) float64 {
		if w, ok := weights[strings.ToLower(topic)]; ok {
			return w
		}
		return 1
	}

	var sections []store.SectionInput

	// Weather: the newest forecast of each weather source.
	var places []any
	seenPlace := map[int64]bool{}
	for _, it := range items {
		if it.SourceKind != "weather" || seenPlace[it.SourceID] || it.Data == nil {
			continue
		}
		seenPlace[it.SourceID] = true
		places = append(places, it.Data)
	}
	if len(places) > 0 {
		sections = append(sections, store.SectionInput{Kind: "weather", Status: "ok",
			Content: map[string]any{"places": places}})
	}
	personal := Personal(items, now)
	sections = append(sections, personal...)

	// News, grouped by topic. A story carried by two feeds is printed once.
	type group struct {
		name       string
		weight     float64
		articles   []store.ArticleInput
		candidates []int64 // what the AI may choose from: more than is printed
	}
	groups := map[string]*group{}
	seenTitle := map[string]bool{}
	for _, it := range items {
		if (it.SourceKind != "rss" && it.SourceKind != "search") || strings.TrimSpace(it.Title) == "" {
			continue
		}
		when := it.PublishedAt
		if when.IsZero() {
			when = it.FetchedAt
		}
		if now.Sub(when) > max(Window, store.Reach(it.Reach)) {
			continue
		}
		key := normalise(it.Title)
		if seenTitle[key] {
			continue
		}
		topic := strings.TrimSpace(it.Topic)
		if topic == "" {
			topic = GeneralTopic
		}
		w := weightOf(topic)
		g := groups[strings.ToLower(topic)]
		if g == nil {
			g = &group{name: topic, weight: w}
			groups[strings.ToLower(topic)] = g
		}
		n := storiesFor(w)
		if len(g.candidates) >= poolFor(n) {
			continue
		}
		seenTitle[key] = true
		g.candidates = append(g.candidates, it.ID)
		if len(g.articles) >= n {
			continue
		}
		g.articles = append(g.articles, store.ArticleInput{ItemID: it.ID, SourceID: it.SourceID, SourceName: publisher(it),
			Headline: it.Title, Summary: teaser(it), URL: it.URL, Topic: topic, PublishedAt: it.PublishedAt, Image: it.Image})
	}
	var ordered []*group
	for _, g := range groups {
		if len(g.articles) > 0 {
			ordered = append(ordered, g)
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.weight != b.weight {
			return a.weight > b.weight
		}
		if (a.name == GeneralTopic) != (b.name == GeneralTopic) {
			return b.name == GeneralTopic // untagged news after named topics
		}
		return a.name < b.name
	})
	for _, g := range ordered {
		sections = append(sections, store.SectionInput{Kind: "news:" + g.name, NeedsAI: true, Status: "fallback",
			Provider: "none", Articles: g.articles,
			Content: map[string]any{"title": g.name, "limit": storiesFor(g.weight), "candidates": g.candidates}})
	}
	// The front page: written by the AI from everything else; without AI it
	// stays empty and isn't shown.
	if len(ordered) > 0 || len(places) > 0 || len(personal) > 0 {
		sections = append([]store.SectionInput{{Kind: "briefing", NeedsAI: true, Status: "fallback", Provider: "none",
			Content: map[string]any{}}}, sections...)
	}
	return sections
}

// poolFor is how many stories a section keeps as candidates: ranking by the
// reader's taste narrows them to candidatesFor before the AI chooses.
func poolFor(n int) int {
	return min(60, max(24, 6*n))
}

// candidatesFor is how many stories the AI chooses from to print n:
// enough to leave out the weak ones, few enough for a small model.
func candidatesFor(n int) int {
	return min(30, max(12, 3*n))
}

// teaser is the plain paper's summary: the feed's own if it has a real
// one, otherwise the start of the story.
func teaser(it store.DigestItem) string {
	if len(strings.TrimSpace(it.Body)) >= 80 {
		return Shorten(it.Body, 420)
	}
	return Shorten(it.Story(), 420)
}

// publisher is who wrote the story: the original publisher for search
// results, otherwise the feed's name.
func publisher(it store.DigestItem) string {
	if p, ok := it.Data["publisher"].(string); ok && strings.TrimSpace(p) != "" {
		return p
	}
	return it.SourceName
}

// normalise reduces a headline to letters and digits, for spotting the same
// story from two feeds.
func normalise(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Shorten cuts text to about n bytes at a word boundary, adding an ellipsis.
func Shorten(s string, n int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if len(s) <= n {
		return s
	}
	cut := strings.LastIndexByte(s[:n], ' ')
	if cut < n/2 {
		cut = n
	}
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " ,;:.-") + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// Builder saves editions.
type Builder struct {
	Store  *store.Store
	Now    func() time.Time
	Log    *slog.Logger
	Models func(context.Context) (Models, error) // nil: from the AI settings
	Hub    *modelhub.Hub                         // local calls go through its queue; nil: straight to Ollama, unreported
}

// Build makes today's paper for the user: first the plain edition, saved at
// once, then the AI pass over it. It returns the date.
func (b *Builder) Build(ctx context.Context, userID string, opt WriteOptions) (string, error) {
	date, err := b.BuildToday(ctx, userID)
	if err != nil {
		return date, err
	}
	return date, b.Write(ctx, userID, date, opt)
}

// notReprinted leaves out the stories from sources that look back further
// than a day which an earlier edition has already printed: a week's listing
// is printed once, not every day of the week.
func notReprinted(items []store.DigestItem, printed map[int64]bool) []store.DigestItem {
	out := items[:0:0]
	for _, it := range items {
		if it.Reach != "" && printed[it.ID] {
			continue
		}
		out = append(out, it)
	}
	return out
}

// BuildToday makes (or remakes) the user's edition for today in their time
// zone and returns its date.
func (b *Builder) BuildToday(ctx context.Context, userID string) (string, error) {
	now := time.Now()
	if b.Now != nil {
		now = b.Now()
	}
	prefs, err := b.Store.Prefs(ctx, userID)
	if err != nil {
		return "", err
	}
	loc, err := time.LoadLocation(prefs.Timezone)
	if err != nil {
		loc = time.UTC
	}
	date := now.In(loc).Format("2006-01-02")
	topics, err := b.Store.Topics(ctx, userID)
	if err != nil {
		return "", err
	}
	items, err := b.Store.ItemsForEdition(ctx, userID, now.Add(-Window))
	if err != nil {
		return "", err
	}
	printed, err := b.Store.PrintedBefore(ctx, userID, date, 8)
	if err != nil {
		return "", err
	}
	items = notReprinted(items, printed)
	_, err = b.Store.SaveEdition(ctx, userID, date, Plain(items, topics, now.In(loc)))
	return date, err
}
