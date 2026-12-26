package edition

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/modelhub"
	"ai-newspaper/internal/store"
)

// Models are the writers available for one run. Local is nil when no local
// model is set up; Cloud is nil when no cloud model is set up.
type Models struct {
	Local LocalModel
	Cloud ai.Model
	// Embed and EmbedModel rank stories by the reader's ratings; nil
	// without an embedding model.
	Embed      Embedder
	EmbedModel string
}

// LocalModel is the reader's own model: one that may be asleep.
type LocalModel interface {
	ai.Model
	WaitUntilUp(ctx context.Context, every time.Duration) error
}

// LoadModels builds the writers from the server's AI settings. With hub,
// the local models are called through model-hub's GPU queue, like the
// crossword's; without it (no model-hub set up), straight to Ollama.
func LoadModels(ctx context.Context, st *store.Store, hub *modelhub.Hub) (Models, error) {
	var m Models
	a, err := st.AISettings(ctx)
	if err != nil {
		return m, err
	}
	if a.LocalURL != "" && a.LocalModel != "" {
		if hub != nil {
			m.Local = &queuedLocal{ai.Queued{Hub: hub, Model: a.LocalModel, Priority: modelhub.Bulk}}
		} else {
			m.Local = ai.NewOllama(a.LocalURL, a.LocalModel)
		}
	}
	if a.LocalURL != "" && a.EmbedModel != "" {
		if hub != nil {
			m.Embed = &ai.Queued{Hub: hub, Model: a.EmbedModel, Priority: modelhub.Bulk, Kind: "embed"}
		} else {
			m.Embed = ai.NewOllama(a.LocalURL, a.EmbedModel)
		}
		m.EmbedModel = a.EmbedModel
	}
	if a.CloudConfigured() {
		key, err := st.CloudKey(ctx)
		if err != nil {
			return m, fmt.Errorf("cloud key: %w", err)
		}
		if a.CloudProvider == "anthropic" && key != "" {
			m.Cloud = ai.NewAnthropic(key, a.CloudModel)
		}
	}
	return m, nil
}

// Provider choices for a run: "auto" uses the reader's own model and falls
// back to the cloud when their preferences allow it; "local" and "cloud"
// use only that one (Regenerate).
const (
	Auto  = "auto"
	Local = "local"
	Cloud = "cloud"
)

// cloudAllowed says whether a section with items of these privacy classes
// may go to the cloud under the reader's cloud mode.
func cloudAllowed(mode string, private bool) bool {
	switch mode {
	case "all":
		return true
	case "public":
		return !private
	}
	return false
}

// WriteOptions tune an AI pass.
type WriteOptions struct {
	Provider string        // Auto, Local or Cloud
	Wait     time.Duration // how long to wait for the local model's computer to wake
	Kinds    []string      // only these sections; empty = every section needing AI

	// With model-hub's queue: how long a call may stay queued (at least a
	// minute, and never most of the time that's left), instead of Wait.
	QueueWait time.Duration
	Run       *Run // shared by the readers of one run; nil for a single paper
}

// Write rewrites the AI sections of the user's edition for date, one at a
// time, saving each as it's done, so the paper is readable throughout and a
// failure costs only its own section. A section that can't be written keeps
// its plain version, marked failed (or fallback when no model is set up).
func (b *Builder) Write(ctx context.Context, userID, date string, opt WriteOptions) error {
	log := b.log()
	m, err := b.models(ctx)
	if err != nil {
		return err
	}
	prefs, err := b.Store.Prefs(ctx, userID)
	if err != nil {
		return err
	}
	ed, err := b.Store.EditionByDate(ctx, userID, date)
	if err != nil {
		return err
	}
	if opt.Provider == "" {
		opt.Provider = Auto
	}
	want := map[string]bool{}
	for _, k := range opt.Kinds {
		want[k] = true
	}
	var todo []store.Section
	for _, sec := range ed.Sections {
		if sec.NeedsAI && (len(want) == 0 || want[sec.Kind]) {
			todo = append(todo, sec)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	if m.Local == nil && (m.Cloud == nil || !cloudAllowed(prefs.CloudMode, false)) && opt.Provider == Auto {
		return nil // no AI set up: the plain paper is the paper
	}

	// Is the reader's own model there? Give a sleeping computer time to wake.
	var localErr error
	if m.Local == nil {
		localErr = errors.New("no local model is set up")
	} else if opt.Provider != Cloud {
		wctx, cancel := context.WithTimeout(ctx, max(opt.Wait, 5*time.Second))
		localErr = m.Local.WaitUntilUp(wctx, 20*time.Second)
		cancel()
		if localErr != nil {
			log.Warn("local model unavailable", "err", localErr)
		}
	}

	var kinds []string
	for _, sec := range todo {
		kinds = append(kinds, sec.Kind)
	}
	if err := b.Store.MarkSections(ctx, userID, date, kinds, "pending", ""); err != nil {
		return err
	}

	w := &writer{b: b, userID: userID, date: date, prefs: prefs, opt: opt, models: m, localErr: localErr}
	if err := w.loadReader(ctx); err != nil {
		log.Warn("reader context", "err", err)
	}
	// Embeddings for every section first, in one batch (one model at a time
	// on the GPU), then news, then the front page, which sums up the news.
	w.prefetchEmbeddings(ctx, todo)
	for _, sec := range todo {
		if sec.Kind != "briefing" {
			w.section(ctx, sec)
		}
	}
	for _, sec := range todo {
		if sec.Kind == "briefing" {
			w.briefing(ctx, sec)
		}
	}
	return nil
}

type writer struct {
	b        *Builder
	userID   string
	date     string
	prefs    *store.Prefs
	opt      WriteOptions
	models   Models
	localErr error

	readerName string
	ratings    []store.Rating
	taste      Taste
	embedder   Embedder
	embedModel string
	embedOff   bool // a queued embedding failed: use only the saved ones
}

func (w *writer) loadReader(ctx context.Context) error {
	if u, err := w.b.Store.UserByID(ctx, w.userID); err == nil {
		w.readerName = u.DisplayName
	}
	var err error
	w.ratings, err = w.b.Store.RecentRatings(ctx, w.userID, 30)
	if err != nil {
		return err
	}
	signals, err := w.b.Store.Signals(ctx, w.userID, w.b.now().AddDate(0, 0, -180))
	w.taste = TasteFrom(signals, w.b.now())
	if w.localErr == nil {
		w.embedder, w.embedModel = w.models.Embed, w.models.EmbedModel
	}
	return err
}

// generate runs one request on the chosen model(s): local first, then the
// cloud if allowed. It returns the model that answered.
func (w *writer) generate(ctx context.Context, ref, kind string, private bool, req ai.Request, decode func(string) error) (ai.Model, error) {
	var tries []ai.Model
	var why []string
	cloudOK := w.models.Cloud != nil && cloudAllowed(w.prefs.CloudMode, private)
	switch w.opt.Provider {
	case Local:
		if w.localErr == nil {
			tries = append(tries, w.models.Local)
		}
	case Cloud:
		if cloudOK {
			tries = append(tries, w.models.Cloud)
		} else if w.models.Cloud == nil {
			why = append(why, "No cloud model is set up.")
		} else {
			why = append(why, "Your privacy settings don't allow this section to go to the cloud.")
		}
	default:
		if w.localErr == nil {
			tries = append(tries, w.models.Local)
		}
		if cloudOK {
			tries = append(tries, w.models.Cloud)
		}
	}
	if w.opt.Provider != Cloud && w.localErr != nil {
		why = append(why, explainLocal(w.localErr))
	}
	// A model that has sent one unusable reply gets a second try: the next one
	// is usually fine.
	retried := map[string]bool{}
	call := func(m ai.Model, limit time.Duration) error {
		gctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		reply, err := m.Generate(gctx, req)
		if err == nil {
			if derr := decode(reply); derr != nil {
				err = fmt.Errorf("%w: %w", errBadReply, derr)
			}
		}
		return err
	}
	for i := 0; i < len(tries); i++ {
		m := tries[i]
		start := time.Now()
		var err error
		if q, ok := m.(*queuedLocal); ok {
			// model-hub logs a queued call as a job by itself.
			wait, total := w.queueLimits(ctx)
			err = call(q.job(kind, ref, wait), total)
		} else {
			err = w.b.Hub.Track(ctx, ref, kind, hubProvider(m), m.Name(), jobReason, func() error {
				return call(m, 15*time.Minute)
			})
		}
		w.b.log().Info("generate", "provider", m.Provider(), "model", m.Name(), "took", time.Since(start).Round(time.Millisecond), "err", err)
		if _, ok := m.(*queuedLocal); ok {
			w.queueResult(ctx, err)
		} else if m.Provider() == "local" && errors.Is(err, ai.ErrUnavailable) {
			w.localErr = err // don't wait on it again for every section
		}
		if err == nil {
			return m, nil
		}
		if errors.Is(err, errBadReply) && !retried[m.Provider()] && ctx.Err() == nil {
			retried[m.Provider()] = true
			i-- // the same model again
			continue
		}
		if m.Provider() == "local" {
			why = append(why, "Your own model failed: "+clipErr(err))
		} else {
			why = append(why, "The cloud model failed: "+clipErr(err))
		}
	}
	if len(why) == 0 {
		why = append(why, "No AI model is available.")
	}
	return nil, errors.New(strings.Join(why, " "))
}

func explainLocal(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ai.ErrUnavailable):
		return "Your AI computer didn't answer (it may be off or asleep)."
	case strings.Contains(err.Error(), "no local model"):
		return "No local model is set up."
	default:
		return "Your AI computer answered, but: " + clipErr(err)
	}
}

func clipErr(err error) string {
	s := err.Error()
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// ------------------------------------------------------------------- news --

type storyPick struct {
	ID      int    `json:"id"`
	Summary string `json:"summary"`
}

type newsAnswer struct {
	Intro   string      `json:"intro"`
	Stories []storyPick `json:"stories"`
}

var newsSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"intro": map[string]any{"type": "string"},
		"stories": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "integer"},
				"summary": map[string]any{"type": "string"},
			},
			"required": []string{"id", "summary"},
		}},
	},
	"required": []string{"intro", "stories"},
}

const editorSystem = `You are the editor of a personal morning newspaper written for one reader.
You choose the stories worth their time and write short, accurate summaries in plain, warm English.
Rules: use only facts given to you; never invent names, numbers, quotes or details. No clickbait, no
hype, no exclamation marks. If you are given only a headline, say plainly what the story is about and
nothing more.`

func (w *writer) section(ctx context.Context, sec store.Section) {
	title, _ := sec.Content["title"].(string)
	limit := intOf(sec.Content["limit"], len(sec.Articles))
	ids := int64s(sec.Content["candidates"])
	cands, err := w.b.Store.ItemsByIDs(ctx, w.userID, ids)
	if err == nil && len(cands) == 0 {
		err = errors.New("no stories to choose from")
	}
	if err == nil && sec.Kind != "mail" {
		// The best fits for this reader go to the AI to choose from.
		cands = w.rank(ctx, cands)
		if n := candidatesFor(limit); len(cands) > n {
			cands = cands[:n]
		}
	}
	out := store.SectionInput{Kind: sec.Kind, NeedsAI: true, Content: sec.Content, Articles: plainArticles(sec)}
	if err != nil {
		w.save(ctx, failed(out, err.Error()))
		return
	}
	private, listings := false, false
	description := ""
	for _, c := range cands {
		private = private || c.Privacy == "private"
		listings = listings || c.Reach != ""
		if description == "" {
			description = c.Description
		}
	}

	isMail := sec.Kind == "mail"
	if len(out.Articles) == 0 && !isMail {
		// An earlier pass chose none of these; if this one fails, the plain
		// section still needs its stories.
		for _, c := range cands[:min(limit, len(cands))] {
			out.Articles = append(out.Articles, store.ArticleInput{ItemID: c.ID, SourceID: c.SourceID, SourceName: publisher(c),
				Headline: c.Title, Summary: teaser(c), URL: c.URL, Topic: title, PublishedAt: c.PublishedAt, Image: c.Image})
		}
	}
	var p strings.Builder
	w.readerContext(&p)
	if isMail {
		fmt.Fprintf(&p, `
These are the reader's emails from the last day. Choose up to %d that they should know about this morning:
mail from real people, school, work, appointments, bills or payments due, deliveries, local notices,
and anything that needs a reply or an action. Leave out marketing, newsletters, receipts and routine
automated notifications unless they need action. Choose none if nothing matters.
For each chosen email write "summary": one or two sentences on what it is about and any action, date or
deadline in it. Today is %s. Give dates as the weekday and date ("Thursday, December 17"), never as
"today" or "tomorrow": work those out from the day the email was sent. Never invent details. Also write "intro": one short sentence summing up the inbox
(for example "Two messages need a reply today." or "Nothing in your inbox needs you this morning.").
Refer to emails by their number as "id".
`, limit, w.day().Format(longDay+", 2006"))
		w.mailGuidance(ctx, &p)
		p.WriteString("\nEmails:\n")
	} else {
		fmt.Fprintf(&p, "\nSection: %s\n", title)
		prefer := `Prefer real news
and substantial pieces over listicles, deals, adverts and opinion; skip`
		if description != "" {
			fmt.Fprintf(&p, "What the reader wants from this section, in their words: %s\n", description)
			// Their words come first: someone after events or ideas wants
			// the roundups and listings a news section would pass over.
			prefer = `Follow what the reader
wants above, even where it asks for listings, roundups, events or ideas rather than news; skip adverts and`
		}
		week := ""
		if listings {
			// A week's listings: what's already over is no use this morning.
			week = fmt.Sprintf(`Some candidates are listings and roundups from the last week. Today is %s. A roundup
of many events is a good choice while any of its events are still to come: in its summary name the
best ones still ahead, with their dates. Leave out only a story whose events are all over.

`, w.day().Format(longDay+", 2006"))
		}
		fmt.Fprintf(&p, `
Choose up to %d stories for this section from the candidates below, best first. %s anything the
reader would not want; never choose two stories about the same event. Choose fewer if there aren't %d
good ones.
For each story write "summary": 1 to 3 sentences using only that candidate's text.
Also write "intro": one short sentence about what stands out in the stories you chose today, as a
newspaper's section teaser would (not a description of the section, no greeting). Refer to
candidates by their number as "id".

%sCandidates:
`, limit, prefer, limit, week)
	}
	room := textRoom(cands)
	for i, c := range cands {
		fmt.Fprintf(&p, "\n[%d] %s\n    From: %s", i+1, c.Title, publisherOrSender(c))
		if !c.PublishedAt.IsZero() && isMail {
			fmt.Fprintf(&p, " · sent %s", c.PublishedAt.In(w.loc()).Format(longDay))
		} else if !c.PublishedAt.IsZero() {
			fmt.Fprintf(&p, " · %s", ago(c.PublishedAt, w.b.now()))
		}
		if body := Shorten(c.Story(), room[i]); body != "" {
			fmt.Fprintf(&p, "\n    Text: %s", body)
		}
		p.WriteString("\n")
	}

	var ans newsAnswer
	m, err := w.generate(ctx, w.sectionRef(sec.Kind), "write", private, ai.Request{System: editorSystem, Prompt: p.String(), Schema: newsSchema, MaxTokens: 4096},
		func(reply string) error {
			ans = newsAnswer{}
			if err := ai.DecodeJSON(reply, &ans); err != nil {
				return err
			}
			seen := map[int]bool{}
			var keep []storyPick
			for _, s := range ans.Stories {
				if s.ID < 1 || s.ID > len(cands) || seen[s.ID] || strings.TrimSpace(s.Summary) == "" {
					continue
				}
				seen[s.ID] = true
				keep = append(keep, s)
				if len(keep) == limit {
					break
				}
			}
			// An empty list is an answer: none of the stories were worth
			// printing. No list, or one with nothing usable in it, isn't.
			if len(keep) == 0 && !isMail && (ans.Stories == nil || len(ans.Stories) > 0) {
				return errors.New("the model's choice of stories couldn't be used")
			}
			ans.Stories = keep
			return nil
		})
	if err != nil {
		w.save(ctx, failed(out, err.Error()))
		return
	}
	var arts []store.ArticleInput
	for _, s := range ans.Stories {
		c := cands[s.ID-1]
		arts = append(arts, store.ArticleInput{ItemID: c.ID, SourceID: c.SourceID, SourceName: publisherOrSender(c),
			Headline: c.Title, Summary: strings.TrimSpace(s.Summary), URL: c.URL, Topic: title, PublishedAt: c.PublishedAt, Image: c.Image})
	}
	content := copyContent(sec.Content)
	content["intro"] = strings.TrimSpace(ans.Intro)
	if len(arts) == 0 && !isMail {
		delete(content, "intro") // it would introduce stories that aren't there
	}
	w.save(ctx, store.SectionInput{Kind: sec.Kind, NeedsAI: true, Status: "ok", Provider: m.Provider(), Model: m.Name(),
		Content: content, Articles: arts})
}

// How much of each candidate's text the model is shown: storyRoom as a
// rule, and up to listingRoom of a listing, best-ranked first, while the
// texts together stay within sectionRoom (the model's context is 16k
// tokens, and a week's roundup lists its events far down).
const storyRoom, listingRoom, sectionRoom = 900, 3000, 30000

// textRoom is how many characters of each candidate's text to show.
func textRoom(cands []store.DigestItem) []int {
	room := make([]int, len(cands))
	left := sectionRoom
	for i, c := range cands {
		room[i] = min(storyRoom, len(c.Story()))
		left -= room[i]
	}
	for i, c := range cands {
		if c.Reach == "" || left <= 0 {
			continue
		}
		more := min(listingRoom, len(c.Story())) - room[i]
		if more > 0 {
			more = min(more, left)
			room[i] += more
			left -= more
		}
	}
	return room
}

// mailGuidance tells the model what the reader said about their mail and
// how they rated mail before. It goes only into the mail prompt, which is
// private (it stays on the reader's own model unless they allowed all to go
// to the cloud).
func (w *writer) mailGuidance(ctx context.Context, p *strings.Builder) {
	if note, err := w.b.Store.MailNote(ctx, w.userID); err == nil && note != "" {
		fmt.Fprintf(p, "\nWhat the reader says about their mail, in their own words (follow it):\n%s\n", note)
	}
	rs, err := w.b.Store.MailRatings(ctx, w.userID, 30)
	if err != nil || len(rs) == 0 {
		return
	}
	var want, skip strings.Builder
	for _, r := range rs {
		line := fmt.Sprintf("- From %s: %s\n", Shorten(r.Sender, 80), Shorten(r.Subject, 120))
		if r.Up {
			want.WriteString(line)
		} else {
			skip.WriteString(line)
		}
	}
	if want.Len() > 0 {
		fmt.Fprintf(p, "\nThe reader wants to see mail like these:\n%s", want.String())
	}
	if skip.Len() > 0 {
		fmt.Fprintf(p, "\nThe reader doesn't want to see mail like these; leave out mail of the same kind:\n%s", skip.String())
	}
}

// calmRule is added when the reader asked for a calm paper.
const calmRule = `The reader asked for a calm paper: leave out outrage bait, celebrity gossip, crime reported for
shock, culture-war fights and doom-laden pieces unless they directly affect the reader's life or
community. Important news stays in, told plainly and without alarm.
`

// publisherOrSender is who a candidate is from.
func publisherOrSender(c store.DigestItem) string {
	if c.SourceKind == "gmail" {
		if a := str(c.Data["address"]); a != "" && a != sender(c) {
			return sender(c) + " <" + a + ">"
		}
		return sender(c)
	}
	return publisher(c)
}

// readerContext tells the model who it's writing for.
func (w *writer) readerContext(p *strings.Builder) {
	if w.prefs.Calm {
		p.WriteString(calmRule)
	}
	if w.readerName != "" {
		fmt.Fprintf(p, "The reader is %s.\n", w.readerName)
	}
	if s := strings.TrimSpace(w.prefs.Profile); s != "" {
		fmt.Fprintf(p, "What they want from their paper, in their words: %s\n", s)
	}
	if s := strings.TrimSpace(w.prefs.LearnedNote); s != "" {
		fmt.Fprintf(p, "What the paper has learned about their taste: %s\n", s)
	}
	var up, down []string
	for _, r := range w.ratings {
		if r.Up && len(up) < 12 {
			up = append(up, r.Headline)
		} else if !r.Up && len(down) < 12 {
			down = append(down, r.Headline)
		}
	}
	if len(up) > 0 {
		fmt.Fprintf(p, "Stories they liked recently:\n- %s\n", strings.Join(up, "\n- "))
	}
	if len(down) > 0 {
		fmt.Fprintf(p, "Stories they didn't want:\n- %s\n", strings.Join(down, "\n- "))
	}
}

// --------------------------------------------------------------- briefing --

type briefingAnswer struct {
	Headline string `json:"headline"`
	Body     string `json:"body"`
}

var briefingSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"headline": map[string]any{"type": "string"},
		"body":     map[string]any{"type": "string"},
	},
	"required": []string{"headline", "body"},
}

// The front page has its own voice. It isn't told the reader's interests:
// the stories are already chosen to fit them, and a model that knows them
// explains its choices ("which aligns with your interest in...").
const briefingSystem = `You write the front-page column of a small daily newspaper. You write like an
experienced newspaper reporter: concrete, unhurried, specific.
Rules:
- Use only facts given to you. Never invent names, numbers, quotes or details.
- Report the news itself: who did what, where, and what came of it. Never describe an article, say
  that a story is interesting, important or relevant, or say why it was chosen.
- Short declarative sentences with strong verbs. Let one subject follow another without "also",
  "additionally" or "meanwhile".
- Name days exactly as they are given to you. Never work out a date yourself.
- No hype, no advice, no exclamation marks.`

// stockPhrases are the ones that make the column read like a chatbot.
var stockPhrases = []string{"your interest", "aligns with", "worth reading", "worth your time", "relevant",
	"additionally", "among the stories", "you should also", "you have time to", "stay informed", "significant update"}

// draftProblems is what the editor sends a draft back for. wrongDay is the
// serious one: the draft says "tomorrow" though nothing given falls then.
func draftProblems(ans briefingAnswer, prompt string) (problems []string, wrongDay bool) {
	draft := strings.ToLower(ans.Headline + " " + ans.Body)
	if strings.Contains(draft, "tomorrow") && !strings.Contains(strings.ToLower(prompt), "tomorrow") {
		wrongDay = true
		problems = append(problems, `It says "tomorrow", but nothing you were given happens tomorrow. Use the weekday and date given.`)
	}
	for _, s := range stockPhrases {
		if strings.Contains(draft, s) {
			problems = append(problems, fmt.Sprintf("It uses the stock phrase %q. Report the fact itself instead.", s))
		}
	}
	return problems, wrongDay
}

// writeBriefing asks for the column, and once more if the draft has
// problems. A draft that only reads badly is still printed; one that
// still has a day wrong is not.
func (w *writer) writeBriefing(ctx context.Context, kind, prompt string, private bool) (briefingAnswer, ai.Model, error) {
	var ans briefingAnswer
	decode := func(reply string) error {
		ans = briefingAnswer{}
		if err := ai.DecodeJSON(reply, &ans); err != nil {
			return err
		}
		if strings.TrimSpace(ans.Body) == "" {
			return errors.New("the model wrote an empty briefing")
		}
		return nil
	}
	// The style request isn't a fact: drafts are checked against prompt alone.
	ask := prompt
	if s := strings.TrimSpace(w.prefs.Style); s != "" {
		ask += "\n\nHow the reader asked for this column to be written. Follow it, also where it differs on length or\norder, but keep to the facts and days given:\n" + s
	}
	req := ai.Request{System: briefingSystem, Prompt: ask, Schema: briefingSchema, MaxTokens: 1024}
	m, err := w.generate(ctx, w.sectionRef(kind), "write", private, req, decode)
	if err != nil {
		return ans, nil, err
	}
	problems, wrongDay := draftProblems(ans, prompt)
	if len(problems) == 0 {
		return ans, m, nil
	}
	first := ans
	req.Prompt = fmt.Sprintf("%s\n\nYour first draft was:\n%s\n%s\n\nRewrite it to fix these problems:\n- %s",
		ask, first.Headline, first.Body, strings.Join(problems, "\n- "))
	m2, err := w.generate(ctx, w.sectionRef(kind), "write", private, req, decode)
	if err == nil {
		if _, stillWrong := draftProblems(ans, prompt); !stillWrong {
			return ans, m2, nil
		}
	}
	if !wrongDay {
		return first, m, nil
	}
	return ans, nil, errors.New("The model got a date wrong, so its front page was left out.")
}

func (w *writer) briefing(ctx context.Context, sec store.Section) {
	out := store.SectionInput{Kind: sec.Kind, NeedsAI: true, Content: map[string]any{}}
	ed, err := w.b.Store.EditionByDate(ctx, w.userID, w.date)
	if err != nil {
		w.save(ctx, failed(out, err.Error()))
		return
	}
	full, hasPrivate, found := w.briefingPrompt(ed, true)
	if !found {
		w.save(ctx, store.SectionInput{Kind: sec.Kind, NeedsAI: true, Status: "fallback", Content: map[string]any{}})
		return
	}
	ans, m, err := w.writeBriefing(ctx, sec.Kind, full, hasPrivate)
	if err != nil && hasPrivate && w.models.Cloud != nil && cloudAllowed(w.prefs.CloudMode, false) && w.opt.Provider != Local {
		// The cloud may only see the public part: write the front page from
		// the weather and the news, leaving the reader's day out.
		if public, _, ok := w.briefingPrompt(ed, false); ok {
			ans, m, err = w.writeBriefing(ctx, sec.Kind, public, false)
		}
	}
	if err != nil {
		w.save(ctx, failed(out, err.Error()))
		return
	}
	w.save(ctx, store.SectionInput{Kind: sec.Kind, NeedsAI: true, Status: "ok", Provider: m.Provider(), Model: m.Name(),
		Content: map[string]any{"headline": strings.TrimSpace(ans.Headline), "body": strings.TrimSpace(ans.Body)}})
}

// briefingPrompt is the front page's prompt. With withPrivate, the reader's
// calendar and mail are included. It reports whether private content went
// in, and whether there was anything to write about.
func (w *writer) briefingPrompt(ed *store.Edition, withPrivate bool) (prompt string, hasPrivate, found bool) {
	today := w.day()
	var p strings.Builder
	if w.prefs.Calm {
		p.WriteString(calmRule)
	}
	fmt.Fprintf(&p, "\nWrite the front-page briefing for the paper of %s.\n", today.Format(longDay+", 2006"))
	for _, s := range ed.Sections {
		switch {
		case s.Kind == "weather":
			if lines := weatherLines(s.Content["places"], w.prefs.Timezone); lines != "" {
				fmt.Fprintf(&p, "\nToday's forecast:\n%s", lines)
				found = true
			}
		case s.Kind == "calendar" && withPrivate:
			days, _ := s.Content["days"].([]any)
			if len(days) == 0 {
				continue
			}
			for i, d := range days {
				d, _ := d.(map[string]any)
				evs, _ := d["events"].([]any)
				if i > 0 && len(evs) == 0 {
					continue
				}
				when := "today"
				if t, err := time.Parse("2006-01-02", str(d["date"])); err == nil {
					when = whenIs(t, today)
				}
				fmt.Fprintf(&p, "\nThe reader's calendar for %s, which is %s:", str(d["label"]), when)
				if len(evs) == 0 {
					p.WriteString(" nothing scheduled.")
				}
				for _, e := range evs {
					ev, _ := e.(map[string]any)
					fmt.Fprintf(&p, "\n- %s: %s", str(ev["time"]), str(ev["title"]))
					if l := str(ev["location"]); l != "" {
						fmt.Fprintf(&p, " (at %s)", l)
					}
					if o := str(ev["owner"]); o != "" {
						fmt.Fprintf(&p, " [%s's event, not the reader's]", o)
					} else if ev["shared"] == true {
						fmt.Fprintf(&p, " [on the shared %q calendar, not the reader's own]", str(ev["calendar"]))
					}
				}
				p.WriteString("\n")
			}
			hasPrivate, found = true, true
		case s.Kind == "mail" && withPrivate && s.Status == "ok":
			p.WriteString("\nEmails worth knowing about:")
			if len(s.Articles) == 0 {
				p.WriteString(" none.")
			}
			for _, a := range s.Articles {
				fmt.Fprintf(&p, "\n- from %s: %s", a.SourceName, Shorten(a.Summary, 300))
				if notes := dateNotes(a.Headline+"\n"+a.Summary, today); notes != "" {
					fmt.Fprintf(&p, " (%s)", notes)
				}
			}
			p.WriteString("\n")
			hasPrivate, found = true, true
		case strings.HasPrefix(s.Kind, "news:") && len(s.Articles) > 0:
			title, _ := s.Content["title"].(string)
			fmt.Fprintf(&p, "\n%s:\n", title)
			for i, a := range s.Articles {
				if i == 3 {
					break
				}
				fmt.Fprintf(&p, "- %s (%s", a.Headline, a.SourceName)
				if !a.PublishedAt.IsZero() {
					fmt.Fprintf(&p, ", published %s", a.PublishedAt.In(w.loc()).Format(longDay))
				}
				p.WriteString(")")
				if a.Summary != "" && s.Status == "ok" {
					fmt.Fprintf(&p, ": %s", Shorten(a.Summary, 300))
				}
				p.WriteString("\n")
				found = true
			}
		}
	}
	p.WriteString(`
Write "headline": at most 10 words, a newspaper headline with a verb, on the strongest item above.
Write "body": one paragraph of 4 to 7 sentences, in this order:
1. The day's weather at home in one sentence, with the high or low. Mention another place only if its
   weather is unusual.
2. What is on the calendar or in the mail that has a date or needs an answer, with its day and time
   as given. Call the reader "you" here and nowhere else. An event marked as someone else's is theirs,
   not the reader's: write "Sam has the dentist", never "you have". If nothing does, skip this.
3. The two or three strongest news stories, each told in a sentence or two by its most telling fact.
No greeting, no sign-off, no lists, and no mention of "the reader", articles, sections or interests.`)
	return p.String(), hasPrivate, found
}

// weatherLines is today's forecast for each place, one per line, home (the
// place in the reader's time zone) first. The temperature "now" is left out:
// it was measured in the middle of the night.
func weatherLines(places any, homeZone string) string {
	list, _ := places.([]any)
	var home, away strings.Builder
	for _, x := range list {
		pl, _ := x.(map[string]any)
		day, _ := pl["today"].(map[string]any)
		high, ok1 := day["high"].(float64)
		low, ok2 := day["low"].(float64)
		if !ok1 || !ok2 {
			continue
		}
		units, _ := pl["units"].(map[string]any)
		out, label := &away, ""
		if home.Len() == 0 && str(pl["timezone"]) == homeZone {
			out, label = &home, " (home)"
		}
		fmt.Fprintf(out, "- %s%s: ", str(pl["place"]), label)
		if c := str(day["condition"]); c != "" {
			fmt.Fprintf(out, "%s, ", strings.ToLower(c))
		}
		fmt.Fprintf(out, "high %.0f%s, low %.0f%s", high, str(units["temperature"]), low, str(units["temperature"]))
		if r, ok := day["rain_chance"].(float64); ok {
			fmt.Fprintf(out, ", %.0f%% chance of rain or snow", r)
		}
		out.WriteString("\n")
	}
	return home.String() + away.String()
}

// ---------------------------------------------------------------- helpers --

// day is the paper's date.
func (w *writer) day() time.Time {
	d, _ := time.Parse("2006-01-02", w.date)
	return d
}

// loc is the reader's time zone.
func (w *writer) loc() *time.Location {
	if l, err := time.LoadLocation(w.prefs.Timezone); err == nil {
		return l
	}
	return time.UTC
}

func (w *writer) save(ctx context.Context, sec store.SectionInput) {
	// A fresh context: a cancelled run must still leave the section in a
	// readable, honest state rather than "pending".
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := w.b.Store.ReplaceSection(sctx, w.userID, w.date, sec); err != nil {
		w.b.log().Error("save section", "kind", sec.Kind, "err", err)
	}
}

func failed(sec store.SectionInput, why string) store.SectionInput {
	sec.Status, sec.Provider, sec.Model, sec.Error = "failed", "none", "", why
	return sec
}

// plainArticles turns a section's printed articles back into inputs, to
// keep the plain version when rewriting fails.
func plainArticles(sec store.Section) []store.ArticleInput {
	var out []store.ArticleInput
	for _, a := range sec.Articles {
		out = append(out, store.ArticleInput{ItemID: a.ItemID, SourceID: a.SourceID, SourceName: a.SourceName,
			Headline: a.Headline, Summary: a.Summary, URL: a.URL, Topic: a.Topic, PublishedAt: a.PublishedAt, Image: a.Image})
	}
	return out
}

func copyContent(c map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range c {
		out[k] = v
	}
	return out
}

func intOf(v any, def int) int {
	if f, ok := v.(float64); ok && f > 0 {
		return int(f)
	}
	if def < 1 {
		return 5
	}
	return def
}

func int64s(v any) []int64 {
	list, _ := v.([]any)
	var out []int64
	for _, x := range list {
		if f, ok := x.(float64); ok {
			out = append(out, int64(f))
		}
	}
	return out
}

func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return "within the hour"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	default:
		return t.Format("2 Jan")
	}
}

func (b *Builder) log() *slog.Logger {
	if b.Log != nil {
		return b.Log
	}
	return slog.Default()
}

func (b *Builder) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}
