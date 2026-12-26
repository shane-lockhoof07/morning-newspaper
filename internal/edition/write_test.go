package edition

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/modelhub"
	"ai-newspaper/internal/store"
)

// fakeModel answers news prompts by picking candidates 2 and 1, and
// briefing prompts with a fixed briefing.
type fakeModel struct {
	provider string
	err      error
	reply    string // instead of the usual answers
	first    string // the first reply, before the others
	mu       sync.Mutex
	prompts  []string
}

func (f *fakeModel) Provider() string                                 { return f.provider }
func (f *fakeModel) WaitUntilUp(context.Context, time.Duration) error { return nil }
func (f *fakeModel) Name() string                                     { return "fake-" + f.provider }
func (f *fakeModel) Generate(_ context.Context, r ai.Request) (string, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, r.Prompt)
	first := f.first
	f.first = ""
	f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	if first != "" {
		return first, nil
	}
	if f.reply != "" {
		return f.reply, nil
	}
	if strings.Contains(r.Prompt, `Write "note"`) {
		return `{"note": "- Likes archaeology and digs\n- Skips celebrity news"}`, nil
	}
	if strings.Contains(r.Prompt, "front-page briefing") {
		return `{"headline": "Cold and clear", "body": "Wrap up warm."}`, nil
	}
	return "Here you go:\n```json\n" + `{"intro": "Chips, chips, chips.", "stories": [{"id": 2, "summary": "Second, rewritten."}, {"id": 2, "summary": "dup"}, {"id": 99, "summary": "bad"}, {"id": 1, "summary": "First, rewritten."}]}` + "\n```", nil
}

func writeEnv(t *testing.T, cloudMode string) (*store.Store, string, string) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	db.Migrate(context.Background(), conn)
	keys, _ := crypto.Parse("1:" + crypto.NewKey())
	st := &store.Store{DB: conn, Keys: keys, Now: func() time.Time { return now }}
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "alice", "Alice", "correct horse battery", false)
	st.SavePrefs(ctx, u, store.Prefs{CloudMode: cloudMode, Timezone: "UTC", Profile: "I like chips."})
	src, _ := st.AddSource(ctx, u, store.SourceInput{Kind: "search", Name: "Tech",
		Config: map[string]string{"description": "Semiconductors, not phones"}})
	var items []store.Item
	for i := range 3 {
		items = append(items, store.Item{ExternalID: fmt.Sprint(i), Title: fmt.Sprintf("Chip story %d", i),
			URL: fmt.Sprintf("https://e.example/%d", i), Data: map[string]any{"publisher": "Pub " + fmt.Sprint(i)},
			PublishedAt: now.Add(-time.Duration(i+1) * time.Hour)})
	}
	st.SaveItems(ctx, src, items)
	b := &Builder{Store: st, Now: func() time.Time { return now }}
	date, err := b.BuildToday(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	return st, u, date
}

func TestWriteRewritesSectionsAndTheFrontPage(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	local := &fakeModel{provider: "local"}
	b := &Builder{Store: st, Now: func() time.Time { return now },
		Models: func(context.Context) (Models, error) { return Models{Local: local}, nil }}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	ed, _ := st.EditionByDate(ctx, u, date)
	if ed.Status != "ok" {
		t.Fatalf("edition status %s", ed.Status)
	}
	brief, news := ed.Sections[0], ed.Sections[1]
	if brief.Status != "ok" || brief.Content["headline"] != "Cold and clear" || brief.Model != "fake-local" {
		t.Errorf("briefing %+v", brief)
	}
	if news.Status != "ok" || news.Content["intro"] != "Chips, chips, chips." || len(news.Articles) != 2 {
		t.Fatalf("news %+v", news)
	}
	if a := news.Articles[0]; a.Headline != "Chip story 1" || a.Summary != "Second, rewritten." || a.SourceName != "Pub 1" {
		t.Errorf("first pick %+v", a)
	}
	p := local.prompts[0]
	// The reader's words for the section come before the paper's own taste
	// for news over listings.
	if !strings.Contains(p, "Follow what the reader\nwants above") || strings.Contains(p, "over listicles") {
		t.Errorf("the reader's words don't lead:\n%s", p)
	}
	for _, want := range []string{"Alice", "I like chips.", "Semiconductors, not phones", "[3] Chip story 2", "From: Pub 0"} {
		if !strings.Contains(p, want) {
			t.Errorf("news prompt lacks %q", want)
		}
	}
	if !strings.Contains(local.prompts[1], "Chip story 1") {
		t.Error("briefing prompt lacks the chosen stories")
	}
}

func TestWriteFailureKeepsThePlainPaperAndExplains(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	b := &Builder{Store: st, Now: func() time.Time { return now },
		Models: func(context.Context) (Models, error) {
			return Models{Local: ai.NewOllama("http://127.0.0.1:1", "m")}, nil // nothing listens there
		}}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	ed, _ := st.EditionByDate(ctx, u, date)
	if ed.Status != "partial" {
		t.Fatalf("status %s", ed.Status)
	}
	news := ed.Sections[1]
	if news.Status != "failed" || !strings.Contains(news.Error, "didn't answer") || len(news.Articles) != 3 ||
		news.Articles[0].Headline != "Chip story 0" {
		t.Fatalf("failed section %+v", news)
	}
}

func TestCloudFallbackRespectsPrivacyMode(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		provider string
		want     string // status of the news section
	}{
		{"off", Auto, "failed"},
		{"public", Auto, "ok"},
		{"off", Cloud, "failed"},
		{"public", Cloud, "ok"},
	} {
		st, u, date := writeEnv(t, tc.mode)
		ctx := context.Background()
		cloud := &fakeModel{provider: "cloud"}
		b := &Builder{Store: st, Now: func() time.Time { return now },
			Models: func(context.Context) (Models, error) {
				return Models{Local: ai.NewOllama("http://127.0.0.1:1", "m"), Cloud: cloud}, nil
			}}
		if err := b.Write(ctx, u, date, WriteOptions{Provider: tc.provider}); err != nil {
			t.Fatal(err)
		}
		ed, _ := st.EditionByDate(ctx, u, date)
		if got := ed.Sections[1].Status; got != tc.want {
			t.Errorf("mode %s provider %s: %s (%s)", tc.mode, tc.provider, got, ed.Sections[1].Error)
		}
		if tc.want == "ok" && ed.Sections[1].Provider != "cloud" {
			t.Errorf("provider %s", ed.Sections[1].Provider)
		}
		if tc.want == "failed" && len(cloud.prompts) != 0 {
			t.Errorf("mode %s: the cloud was called", tc.mode)
		}
	}
}

func TestCloudNeverSeesPrivateSectionsInPublicMode(t *testing.T) {
	if cloudAllowed("public", true) || !cloudAllowed("public", false) || cloudAllowed("off", false) || !cloudAllowed("all", true) {
		t.Fatal("cloudAllowed")
	}
}

func TestBadModelAnswerFailsTheSection(t *testing.T) {
	st, u, date := writeEnv(t, "all")
	ctx := context.Background()
	b := &Builder{Store: st, Now: func() time.Time { return now },
		Models: func(context.Context) (Models, error) {
			return Models{Cloud: &fakeModel{provider: "cloud", err: errors.New("overloaded")}}, nil
		}}
	b.Write(ctx, u, date, WriteOptions{Provider: Auto})
	ed, _ := st.EditionByDate(ctx, u, date)
	if s := ed.Sections[1]; s.Status != "failed" || !strings.Contains(s.Error, "cloud model failed: overloaded") {
		t.Fatalf("%+v", s)
	}
}

// A model may find none of the stories worth printing. That's a section with
// nothing in it, not a failure that prints the stories it turned down.
func TestChoosingNoStoriesIsAnAnswer(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	write := func(m *fakeModel) *store.Edition {
		t.Helper()
		b := &Builder{Store: st, Now: func() time.Time { return now },
			Models: func(context.Context) (Models, error) { return Models{Local: m}, nil }}
		if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto, Kinds: []string{"news:Tech"}}); err != nil {
			t.Fatal(err)
		}
		ed, err := st.EditionByDate(ctx, u, date)
		if err != nil {
			t.Fatal(err)
		}
		return ed
	}
	none := &fakeModel{provider: "local", reply: `{"intro": "Nothing stands out.", "stories": []}`}
	s := write(none).Sections[1]
	if s.Status != "ok" || s.Error != "" || len(s.Articles) != 0 || s.Content["intro"] != nil || len(none.prompts) != 1 {
		t.Fatalf("%d calls, %+v", len(none.prompts), s)
	}
	// If a later pass fails, the plain stories are back.
	if s = write(&fakeModel{provider: "local", err: errors.New("broken")}).Sections[1]; s.Status != "failed" || len(s.Articles) != 3 {
		t.Fatalf("after a failure: %+v", s)
	}
}

func TestAnUnusableReplyIsTriedOnceMore(t *testing.T) {
	for _, bad := range []string{`{"intro": "No list."}`, `{"intro": "", "stories": [{"id": 99, "summary": "?"}]}`, "Sorry!"} {
		st, u, date := writeEnv(t, "off")
		ctx := context.Background()
		for _, tc := range []struct {
			m      *fakeModel
			status string
			calls  int
		}{
			{&fakeModel{provider: "local", first: bad}, "ok", 2},
			{&fakeModel{provider: "local", reply: bad}, "failed", 2},
			{&fakeModel{provider: "local", err: errors.New("broken")}, "failed", 1},
		} {
			b := &Builder{Store: st, Now: func() time.Time { return now },
				Models: func(context.Context) (Models, error) { return Models{Local: tc.m}, nil }}
			b.Write(ctx, u, date, WriteOptions{Provider: Auto, Kinds: []string{"news:Tech"}})
			ed, _ := st.EditionByDate(ctx, u, date)
			if s := ed.Sections[1]; s.Status != tc.status || len(tc.m.prompts) != tc.calls {
				t.Errorf("%s: %s after %d calls, want %s after %d", bad, s.Status, len(tc.m.prompts), tc.status, tc.calls)
			}
		}
	}
}

// Mail never goes to the cloud under "public only": the inbox stays plain
// (failed), news is written in the cloud, and the front page is written in
// the cloud from the public part alone.
func TestPrivateMailStaysHome(t *testing.T) {
	st, u, _ := writeEnv(t, "public")
	ctx := context.Background()
	st.EnsureGoogleSources(ctx, u, false, true)
	srcs, _ := st.Sources(ctx, u)
	var gmail int64
	for _, s := range srcs {
		if s.Kind == "gmail" {
			gmail = s.ID
		}
	}
	st.SaveItems(ctx, gmail, []store.Item{{ExternalID: "m1", Title: "Secret plans", Body: "The surprise party is on Friday.",
		Data: map[string]any{"from": "Bob", "address": "bob@example.com"}, PublishedAt: now.Add(-time.Hour)}})
	b := &Builder{Store: st, Now: func() time.Time { return now }}
	date, err := b.BuildToday(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	cloud := &fakeModel{provider: "cloud"}
	b.Models = func(context.Context) (Models, error) {
		return Models{Local: &fakeModel{provider: "local", err: ai.ErrUnavailable}, Cloud: cloud}, nil
	}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	ed, _ := st.EditionByDate(ctx, u, date)
	got := map[string]store.Section{}
	for _, s := range ed.Sections {
		got[s.Kind] = s
	}
	if m := got["mail"]; m.Status != "failed" || len(m.Articles) != 1 || m.Articles[0].Headline != "Secret plans" {
		t.Errorf("mail %+v", m)
	}
	if n := got["news:Tech"]; n.Status != "ok" || n.Provider != "cloud" {
		t.Errorf("news %+v", n)
	}
	if br := got["briefing"]; br.Status != "ok" || br.Provider != "cloud" {
		t.Errorf("briefing %+v", br)
	}
	for _, p := range cloud.prompts {
		if strings.Contains(p, "Secret plans") || strings.Contains(p, "surprise party") || strings.Contains(p, "Bob") {
			t.Fatalf("private mail reached the cloud:\n%s", p)
		}
	}
}

func TestCalmPaperRule(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	p, _ := st.Prefs(ctx, u)
	for _, calm := range []bool{true, false} {
		p.Calm = calm
		st.SavePrefs(ctx, u, *p)
		local := &fakeModel{provider: "local"}
		b := &Builder{Store: st, Now: func() time.Time { return now },
			Models: func(context.Context) (Models, error) { return Models{Local: local}, nil }}
		b.Write(ctx, u, date, WriteOptions{Provider: Auto})
		if has := strings.Contains(local.prompts[0], "calm paper"); has != calm {
			t.Errorf("calm=%v but rule present=%v", calm, has)
		}
	}
}

func TestModelCallsAreReportedToModelHub(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	f := &hubFake{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	local := &fakeModel{provider: "local"}
	b := &Builder{Store: st, Now: func() time.Time { return now }, Hub: modelhub.New(srv.URL, "mh_t", nil),
		Models: func(context.Context) (Models, error) { return Models{Local: local}, nil }}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs) != len(local.prompts) || len(f.jobs) < 2 {
		t.Fatalf("%d jobs for %d model calls", len(f.jobs), len(local.prompts))
	}
	for i, j := range f.jobs {
		ref := j["ref"].(string)
		if !strings.HasPrefix(ref, "paper:"+u+":"+date+":") || j["kind"] != "write" || j["provider"] != "ollama" || j["model"] != "fake-local" {
			t.Errorf("job %d: %v", i, j)
		}
		if f.ends[i]["state"] != "done" {
			t.Errorf("job %d ended %v", i, f.ends[i])
		}
	}
	// A reply that isn't the JSON asked for fails with a short reason that
	// carries nothing from the paper.
	f.jobs, f.ends = nil, nil
	bad := &fakeModel{provider: "local", reply: "Sorry, I can't help with Chip story"}
	b.Models = func(context.Context) (Models, error) { return Models{Local: bad}, nil }
	b.Write(ctx, u, date, WriteOptions{Provider: Auto})
	if len(f.ends) == 0 || f.ends[0]["state"] != "failed" || f.ends[0]["error"] != "bad JSON from model" {
		t.Errorf("ends %v", f.ends)
	}
}

type hubFake struct {
	mu         sync.Mutex
	jobs, ends []map[string]any
}

func (f *hubFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == "POST" {
		f.jobs = append(f.jobs, body)
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"id": %d}`, len(f.jobs))
		return
	}
	f.ends = append(f.ends, body)
}

func TestJobReasonsAreShort(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("%w: dial tcp 10.0.0.1: refused", ai.ErrUnavailable): "model server unreachable",
		context.DeadlineExceeded: "model timeout",
		&ai.StatusError{Who: "cloud model", Code: 429, Msg: "slow down"}:             "rate limited",
		&ai.StatusError{Who: "ollama", Code: 500, Msg: "the prompt was: Dear Alice"}: "ollama HTTP 500",
		errors.New("ollama: model says Dear Alice"):                                  "model error",
	} {
		if got := jobReason(err); got != want || len(got) > 40 {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

func TestMailPromptFollowsTheReader(t *testing.T) {
	st, u, _ := writeEnv(t, "off")
	ctx := context.Background()
	st.EnsureGoogleSources(ctx, u, false, true)
	srcs, _ := st.Sources(ctx, u)
	var gmail int64
	for _, s := range srcs {
		if s.Kind == "gmail" {
			gmail = s.ID
		}
	}
	st.SaveItems(ctx, gmail, []store.Item{
		{ExternalID: "m1", Title: "Your parcel is on its way", Data: map[string]any{"from": "Shipper", "address": "track@ship.example"}, PublishedAt: now.Add(-time.Hour)},
		{ExternalID: "m2", Title: "Dinner Sunday?", Data: map[string]any{"from": "Mum", "address": "mum@example.com"}, PublishedAt: now.Add(-2 * time.Hour)},
	})
	b := &Builder{Store: st, Now: func() time.Time { return now }}
	date, _ := b.BuildToday(ctx, u)
	ed, _ := st.EditionByDate(ctx, u, date)
	for _, s := range ed.Sections {
		for _, a := range s.Articles {
			if a.Headline == "Your parcel is on its way" {
				st.RecordFeedback(ctx, u, a.ID, "down")
			}
		}
	}
	st.SaveMailNote(ctx, u, "Family first; skip delivery updates.")
	local := &fakeModel{provider: "local"}
	b.Models = func(context.Context) (Models, error) { return Models{Local: local}, nil }
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	var mailPrompt string
	for _, p := range local.prompts {
		if strings.Contains(p, "reader's emails") {
			mailPrompt = p
		} else if strings.Contains(p, "delivery updates") || strings.Contains(p, "parcel") {
			t.Errorf("mail guidance leaked into another prompt:\n%s", p)
		}
	}
	if !strings.Contains(mailPrompt, "Family first; skip delivery updates.") ||
		!strings.Contains(mailPrompt, "doesn't want to see mail like these") || !strings.Contains(mailPrompt, "From Shipper: Your parcel is on its way") {
		t.Errorf("mail prompt:\n%s", mailPrompt)
	}
}

func TestListingsAreShownAtLengthWithinTheSectionsRoom(t *testing.T) {
	long := strings.Repeat("Dec. 22: carols in the park. ", 200) // ~5,800 characters
	var cands []store.DigestItem
	for i := 0; i < 15; i++ {
		c := store.DigestItem{Text: long}
		if i%2 == 0 {
			c.Reach = store.ReachWeek
		}
		cands = append(cands, c)
	}
	cands = append(cands, store.DigestItem{Body: "short"})
	room := textRoom(cands)
	total := 0
	for _, n := range room {
		total += n
	}
	if room[0] != listingRoom || room[1] != storyRoom || room[15] != len("short") {
		t.Errorf("first listing %d, first story %d, short one %d", room[0], room[1], room[15])
	}
	if total > sectionRoom {
		t.Errorf("%d characters in all, over %d", total, sectionRoom)
	}
	if room[12] != listingRoom || room[14] <= storyRoom || room[14] >= listingRoom { // the last gets what's left
		t.Errorf("listings %d, %d", room[12], room[14])
	}
}

// queueFake is model-hub with its GPU queue: queued chat calls are answered
// by model, embeddings with one small vector per text. Track's job reports
// (/api/jobs) are recorded apart.
type queueFake struct {
	model    *fakeModel
	mu       sync.Mutex
	requests []map[string]any
	jobs     int
}

func (f *queueFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/jobs" {
		f.jobs++
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"id": %d}`, f.jobs)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/api/requests" {
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 400)
		return
	}
	f.requests = append(f.requests, in)
	body := in["body"].(map[string]any)
	var result any
	switch in["endpoint"] {
	case "embed":
		var vecs [][]float32
		for i := range body["input"].([]any) {
			vecs = append(vecs, []float32{1, float32(i % 3)})
		}
		result = map[string]any{"embeddings": vecs}
	default:
		msgs := body["messages"].([]any)
		reply, _ := f.model.Generate(r.Context(), ai.Request{
			System: msgs[0].(map[string]any)["content"].(string), Prompt: msgs[1].(map[string]any)["content"].(string)})
		result = map[string]any{"message": map[string]any{"content": reply}}
	}
	w.WriteHeader(202)
	json.NewEncoder(w).Encode(map[string]any{"id": len(f.requests), "state": "done", "result": result})
}

func TestEditionCallsGoThroughModelHubQueue(t *testing.T) {
	st, u, date := writeEnv(t, "off")
	ctx := context.Background()
	// Ollama itself must never be called: model-hub's queue runs the calls.
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("called Ollama directly: %s %s", r.Method, r.URL.Path)
		http.Error(w, "no", 500)
	}))
	defer ollama.Close()
	if err := st.SaveAISettings(ctx, store.AISettings{LocalURL: ollama.URL, LocalModel: "gemma4:26b", EmbedModel: "nomic-embed-text"}, "", false); err != nil {
		t.Fatal(err)
	}
	f := &queueFake{model: &fakeModel{provider: "local"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	b := &Builder{Store: st, Now: func() time.Time { return now }, Hub: modelhub.New(srv.URL, "mh_t", nil)}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto, Wait: time.Second}); err != nil {
		t.Fatal(err)
	}
	ed, _ := st.EditionByDate(ctx, u, date)
	for _, s := range ed.Sections {
		if s.NeedsAI && (s.Status != "ok" || s.Provider != "local" || s.Model != "gemma4:26b") {
			t.Errorf("section %s: %s %s %s", s.Kind, s.Status, s.Provider, s.Model)
		}
	}
	chats := 0
	for i, r := range f.requests {
		body := r["body"].(map[string]any)
		ref, _ := r["ref"].(string)
		if r["priority"] != "bulk" || !strings.HasPrefix(ref, "paper:"+u+":"+date+":") {
			t.Errorf("request %d: %v", i, r)
		}
		switch r["endpoint"] {
		case "chat":
			chats++
			if r["model"] != "gemma4:26b" || r["kind"] != "write" || body["think"] != false || body["format"] == nil {
				t.Errorf("chat request %d: %v", i, r)
			}
		case "embed":
			if r["model"] != "nomic-embed-text" || r["kind"] != "embed" || !strings.HasSuffix(ref, ":rank") {
				t.Errorf("embed request %d: %v", i, r)
			}
		default:
			t.Errorf("request %d endpoint %v", i, r["endpoint"])
		}
	}
	if embeds := len(f.requests) - chats; embeds == 0 {
		t.Error("no queued embeddings")
	}
	if chats < 2 || chats != len(f.model.prompts) {
		t.Errorf("%d queued chats for %d model calls", chats, len(f.model.prompts))
	}
	if f.jobs != 0 {
		t.Errorf("%d queued calls also reported with Track", f.jobs)
	}

	// The learned note goes the same way.
	f.requests = nil
	for _, s := range ed.Sections {
		for _, a := range s.Articles {
			st.RecordFeedback(ctx, u, a.ID, "up")
		}
	}
	if err := b.Learn(ctx, u, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.requests); n != 1 || f.requests[0]["kind"] != "learn" || f.requests[0]["ref"] != "learned-note:"+u || f.requests[0]["priority"] != "bulk" {
		t.Errorf("learn requests %v", f.requests)
	}
	// model-hub unloads big models itself.
	b.ReleaseBigModel(ctx)
	if f.jobs != 0 {
		t.Errorf("%d queued calls also reported with Track", f.jobs)
	}
}

func TestEditionFallsBackToCloudWhenTheQueueIsDown(t *testing.T) {
	st, u, date := writeEnv(t, "all")
	ctx := context.Background()
	st.SaveAISettings(ctx, store.AISettings{LocalURL: "http://127.0.0.1:1", LocalModel: "m"}, "", false)
	// model-hub hangs up on every request.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close()
	}))
	defer down.Close()
	hub := modelhub.New(down.URL, "mh_t", nil)
	m, err := LoadModels(ctx, st, hub)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Local.(*queuedLocal); !ok {
		t.Fatalf("local model %T, want queued", m.Local)
	}
	if m, _ := LoadModels(ctx, st, nil); m.Local == nil || m.Local.(*ai.Ollama) == nil {
		t.Fatalf("without model-hub: %T", m.Local)
	}
	cloud := &fakeModel{provider: "cloud"}
	m.Cloud = cloud
	b := &Builder{Store: st, Now: func() time.Time { return now }, Hub: hub,
		Models: func(context.Context) (Models, error) { return m, nil }}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := b.Write(wctx, u, date, WriteOptions{Provider: Auto}); err != nil {
		t.Fatal(err)
	}
	ed, _ := st.EditionByDate(ctx, u, date)
	for _, s := range ed.Sections {
		if s.NeedsAI && (s.Status != "ok" || s.Provider != "cloud") {
			t.Errorf("section %s: %s %s", s.Kind, s.Status, s.Provider)
		}
	}
}

// stuckHub is a model-hub whose queue never starts anything. It counts the
// requests it's sent.
func stuckHub(t *testing.T) (*modelhub.Hub, *atomic.Int64) {
	t.Helper()
	var queued atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			w.WriteHeader(204)
			return
		case r.Method == "POST" && r.URL.Path == "/api/requests":
			queued.Add(1)
		case r.Method == "GET":
			time.Sleep(20 * time.Millisecond)
		}
		fmt.Fprint(w, `{"id": 1, "state": "queued"}`)
	}))
	t.Cleanup(srv.Close)
	return modelhub.New(srv.URL, "mh_t", nil), &queued
}

func stuckBuilder(t *testing.T, st *store.Store) (*Builder, *atomic.Int64) {
	t.Helper()
	st.SaveAISettings(context.Background(), store.AISettings{LocalURL: "http://127.0.0.1:1", LocalModel: "m", EmbedModel: "e"}, "", false)
	hub, queued := stuckHub(t)
	m, err := LoadModels(context.Background(), st, hub)
	if err != nil {
		t.Fatal(err)
	}
	m.Cloud = &fakeModel{provider: "cloud"}
	return &Builder{Store: st, Now: func() time.Time { return now }, Hub: hub,
		Models: func(context.Context) (Models, error) { return m, nil }}, queued
}

func wantCloudPaper(t *testing.T, st *store.Store, u, date string) {
	t.Helper()
	ed, _ := st.EditionByDate(context.Background(), u, date)
	for _, s := range ed.Sections {
		if s.NeedsAI && (s.Status != "ok" || s.Provider != "cloud") {
			t.Errorf("section %s: %s %s %s", s.Kind, s.Status, s.Provider, s.Error)
		}
	}
}

func TestAStuckQueueLeavesTimeForTheCloud(t *testing.T) {
	st, u, date := writeEnv(t, "all")
	b, queued := stuckBuilder(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	run := &Run{}
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Auto, QueueWait: time.Hour, Run: run}); err != nil {
		t.Fatal(err)
	}
	wantCloudPaper(t, st, u, date)
	if n := queued.Load(); n != 1 {
		t.Errorf("queued %d calls, want only the first", n)
	}
	if !run.queueDown {
		t.Error("the next reader isn't told that the queue is stuck")
	}
}

func TestACloudPaperDoesntUseTheQueue(t *testing.T) {
	st, u, date := writeEnv(t, "all")
	b, queued := stuckBuilder(t, st)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Write(ctx, u, date, WriteOptions{Provider: Cloud, QueueWait: time.Hour}); err != nil {
		t.Fatal(err)
	}
	wantCloudPaper(t, st, u, date)
	if n := queued.Load(); n != 0 {
		t.Errorf("queued %d calls", n)
	}
}

func TestLearnFallsBackToTheCloudWhenTheQueueIsStuck(t *testing.T) {
	st, u, date := writeEnv(t, "all")
	b, _ := stuckBuilder(t, st)
	cloud := &fakeModel{provider: "cloud"}
	m, _ := b.Models(context.Background())
	m.Cloud = cloud
	b.Models = func(context.Context) (Models, error) { return m, nil }
	ed, _ := st.EditionByDate(context.Background(), u, date)
	for _, s := range ed.Sections {
		for _, a := range s.Articles {
			st.RecordFeedback(context.Background(), u, a.ID, "up")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := b.Learn(ctx, u, WriteOptions{Provider: Auto, QueueWait: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if len(cloud.prompts) != 1 {
		t.Errorf("%d cloud calls", len(cloud.prompts))
	}
}

func TestQueueLimits(t *testing.T) {
	run := &Run{}
	w := &writer{opt: WriteOptions{QueueWait: time.Hour, Run: run}}
	if wait, total := w.queueLimits(context.Background()); wait != time.Hour || total != time.Hour+queuedRun {
		t.Errorf("no deadline: %s, %s", wait, total)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if wait, total := w.queueLimits(ctx); wait > 5*time.Minute || total > 10*time.Minute {
		t.Errorf("15 minutes left: %s, %s", wait, total)
	}
	// After a failure the next reader gets a minute, until a call works.
	w.queueResult(ctx, ai.ErrUnavailable)
	if wait, _ := w.queueLimits(ctx); wait != queueWaitMin {
		t.Errorf("queue down: %s", wait)
	}
	w.queueResult(ctx, nil)
	if wait, _ := w.queueLimits(context.Background()); wait != time.Hour {
		t.Errorf("queue back: %s", wait)
	}
}
