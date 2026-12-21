package collect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/store"
)

var now = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

const rss2 = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/">
<channel><title>Example</title>
<item>
  <title>Fresh &amp; new</title>
  <link>/articles/1</link>
  <guid isPermaLink="false">id-1</guid>
  <description><![CDATA[<p>First <b>para</b>.</p><script>alert(1)</script><p>Second&nbsp;para &amp; more.</p>]]></description>
  <pubDate>Tue, 8 Dec 2026 09:30:00 GMT</pubDate>
  <dc:creator>Ann Writer</dc:creator>
</item>
<item>
  <title>Old news</title>
  <link>https://example.com/old</link>
  <pubDate>Mon, 30 Nov 2026 09:30:00 +0000</pubDate>
</item>
<item>
  <title>No description</title>
  <link>javascript:alert(1)</link>
  <content:encoded><![CDATA[<div>From content</div>]]></content:encoded>
  <pubDate>2026-12-08T08:00:00Z</pubDate>
</item>
</channel></rss>`

const atom = `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom"><title>A</title>
<entry>
  <id>tag:example.com,2026:1</id>
  <title type="html">Atom &lt;i&gt;entry&lt;/i&gt;</title>
  <link rel="self" href="https://example.com/self"/>
  <link rel="alternate" href="https://example.com/a/1"/>
  <summary>Short summary</summary>
  <updated>2026-12-08T10:00:00-07:00</updated>
  <author><name>Bo</name></author>
</entry>
</feed>`

const rdf = `<?xml version="1.0"?>
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns="http://purl.org/rss/1.0/" xmlns:dc="http://purl.org/dc/elements/1.1/">
<channel><title>R</title></channel>
<item><title>RDF item</title><link>https://example.com/r</link><dc:date>2026-12-08T07:00:00Z</dc:date></item>
</rdf:RDF>`

func TestParseFeedFormats(t *testing.T) {
	es, err := ParseFeed([]byte(rss2))
	if err != nil || len(es) != 3 {
		t.Fatalf("rss: %v %d", err, len(es))
	}
	e := es[0]
	if e.Title != "Fresh & new" || e.ID != "id-1" || e.Author != "Ann Writer" {
		t.Errorf("rss item: %+v", e)
	}
	if e.Summary != "First para.\n\nSecond para & more." {
		t.Errorf("summary %q", e.Summary)
	}
	if !e.Published.Equal(time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)) {
		t.Errorf("date %v", e.Published)
	}
	if es[2].Summary != "From content" {
		t.Errorf("content:encoded fallback %q", es[2].Summary)
	}

	es, err = ParseFeed([]byte(atom))
	if err != nil || len(es) != 1 {
		t.Fatalf("atom: %v %d", err, len(es))
	}
	if es[0].Link != "https://example.com/a/1" || es[0].Title != "Atom entry" || es[0].Author != "Bo" ||
		!es[0].Published.Equal(time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)) {
		t.Errorf("atom entry: %+v", es[0])
	}

	es, err = ParseFeed([]byte(rdf))
	if err != nil || len(es) != 1 || es[0].Title != "RDF item" || es[0].Published.IsZero() {
		t.Fatalf("rdf: %v %+v", err, es)
	}
}

func TestParseFeedRejectsNonFeeds(t *testing.T) {
	for _, body := range []string{"<!DOCTYPE html><html><body><p>Hi</p></body></html>", "not xml at all", `{"json": true}`} {
		if _, err := ParseFeed([]byte(body)); !errors.Is(err, errNotFeed) {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestParseFeedLatin1(t *testing.T) {
	body := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><rss><channel><item><title>Caf\xe9</title></item></channel></rss>")
	es, err := ParseFeed(body)
	if err != nil || len(es) != 1 || es[0].Title != "Café" {
		t.Fatalf("%v %+v", err, es)
	}
}

func TestParseDate(t *testing.T) {
	want := time.Date(2026, 12, 8, 9, 5, 0, 0, time.UTC)
	for _, s := range []string{"Tue, 08 Dec 2026 09:05:00 +0000", "Tue, 8 Dec 2026 09:05:00 GMT", "2026-12-08T09:05:00Z",
		"2026-12-08T02:05:00-07:00", "Tue, 08 Dec 2026 09:05:00 +0000 (UTC)", "8 Dec 2026 09:05:00 +0000"} {
		if got := ParseDate(s); !got.Equal(want) {
			t.Errorf("%q -> %v", s, got)
		}
	}
	if !ParseDate("someday").IsZero() || !ParseDate("").IsZero() {
		t.Error("garbage parsed")
	}
}

func TestText(t *testing.T) {
	cases := map[string]string{
		"plain   text\t here": "plain text here",
		"<p>a</p><p>b</p>":    "a\n\nb",
		"x<br>y":              "x\ny",
		`<style>p{}</style><SCRIPT>bad()</SCRIPT>ok`: "ok",
		"&lt;tag&gt; &amp; &quot;q&quot;":            `<tag> & "q"`,
	}
	for in, want := range cases {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func feedServer(t *testing.T, body string) *httptest.Server {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			w.Header().Set("Content-Type", "application/rss+xml")
			io.WriteString(w, body)
		case "/redirect-private":
			// The name is allowed; the redirect target's IP is not.
			http.Redirect(w, r, "http://127.0.0.1:"+r.URL.Query().Get("port")+"/feed", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestRSSCollect(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	ts := feedServer(t, rss2)
	r := &RSS{Client: NewClient(5 * time.Second), Now: func() time.Time { return now }}
	items, err := r.Collect(context.Background(), store.Source{Name: "Ex", Config: map[string]string{"url": ts.URL + "/feed", "topic": "Tech"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 fresh items (old one dropped), got %d", len(items))
	}
	if items[0].Title != "Fresh & new" || items[0].URL != ts.URL+"/articles/1" || items[0].ExternalID != "id-1" {
		t.Errorf("first: %+v", items[0])
	}
	if items[1].URL != "" {
		t.Errorf("javascript: link kept: %q", items[1].URL)
	}
	if items[1].ExternalID == "" || items[0].Data["topic"] != "Tech" {
		t.Errorf("second: %+v", items[1])
	}
}

func TestRSSCollectLooksBackAWeekForListings(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	ts := feedServer(t, rss2)
	r := &RSS{Client: NewClient(5 * time.Second), Now: func() time.Time { return now.AddDate(0, 0, 5) }}
	for reach, want := range map[string]int{"": 0, store.ReachWeek: 2} {
		items, err := r.Collect(context.Background(), store.Source{Name: "Ex",
			Config: map[string]string{"url": ts.URL + "/feed", "reach": reach}})
		if err != nil || len(items) != want {
			t.Errorf("reach %q: %d items, want %d (%v)", reach, len(items), want, err)
		}
	}
}

func TestClientRefusesPrivateAddresses(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "")
	ts := feedServer(t, rss2)
	r := &RSS{Client: NewClient(5 * time.Second)}
	_, err := r.Collect(context.Background(), store.Source{Config: map[string]string{"url": ts.URL + "/feed"}})
	if !errors.Is(err, ErrPrivateAddress) || !strings.Contains(Explain(err), "private network") {
		t.Fatalf("loopback fetch: %v", err)
	}

	// "localhost" is allowed by name, but it redirects to 127.0.0.1, which isn't.
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "localhost")
	u, _ := url.Parse(ts.URL)
	r = &RSS{Client: NewClient(5 * time.Second)}
	_, err = r.Collect(context.Background(), store.Source{Config: map[string]string{
		"url": "http://localhost:" + u.Port() + "/redirect-private?port=" + u.Port()}})
	if !errors.Is(err, ErrPrivateAddress) {
		t.Fatalf("redirect to a private IP: %v", err)
	}
}

func TestRSSCollectExplainsFailures(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	ts := feedServer(t, "<html><body>a web page</body></html>")
	r := &RSS{Client: NewClient(5 * time.Second)}
	_, err := r.Collect(context.Background(), store.Source{Config: map[string]string{"url": ts.URL + "/feed"}})
	if !strings.Contains(Explain(err), "isn't a news feed") {
		t.Errorf("web page: %v / %s", err, Explain(err))
	}
	_, err = r.Collect(context.Background(), store.Source{Config: map[string]string{"url": ts.URL + "/missing"}})
	if !strings.Contains(Explain(err), "404") {
		t.Errorf("404: %s", Explain(err))
	}
}

const forecastJSON = `{"timezone":"America/Denver","current":{"temperature_2m":28.4,"apparent_temperature":21.9,"weather_code":2,"wind_speed_10m":7.2},
"daily":{"time":["2026-12-08","2026-12-09"],"weather_code":[3,71],"temperature_2m_max":[41.6,33.1],"temperature_2m_min":[22.3,18.0],
"precipitation_probability_max":[5,60],"precipitation_sum":[0,0.3],"wind_speed_10m_max":[12.1,15.0],
"sunrise":["2026-12-08T07:10","2026-12-09T07:11"],"sunset":["2026-12-08T16:37","2026-12-09T16:37"]}}`

func TestWeatherCollect(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	var got url.Values
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		io.WriteString(w, forecastJSON)
	}))
	defer ts.Close()
	wx := &Weather{Client: NewClient(5 * time.Second), BaseURL: ts.URL}
	items, err := wx.Collect(context.Background(), store.Source{Name: "Home",
		Config: map[string]string{"latitude": "39.74", "longitude": "-104.99", "units": "imperial"}})
	if err != nil || len(items) != 1 {
		t.Fatalf("%v %d", err, len(items))
	}
	it := items[0]
	if it.ExternalID != "forecast:2026-12-08" || it.Title != "Home: Overcast, high 42°F, low 22°F" {
		t.Errorf("%q %q", it.ExternalID, it.Title)
	}
	if got.Get("temperature_unit") != "fahrenheit" || got.Get("latitude") != "39.7400" {
		t.Errorf("query %v", got)
	}
	today := it.Data["today"].(map[string]any)
	tomorrow := it.Data["tomorrow"].(map[string]any)
	if today["sunrise"] != "07:10" || today["rain_chance"] != 5 || tomorrow["condition"] != "Light snow" {
		t.Errorf("data %v / %v", today, tomorrow)
	}
}

func newStore(t *testing.T) *store.Store {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	db.Migrate(context.Background(), conn)
	keys, _ := crypto.Parse("")
	return &store.Store{DB: conn, Keys: keys}
}

type fakeCollector struct {
	items []store.Item
	err   error
}

func (f fakeCollector) Collect(context.Context, store.Source) ([]store.Item, error) {
	return f.items, f.err
}

func TestRunnerRecordsOutcomes(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	u, _ := st.CreateUser(ctx, "alice", "", "correct horse battery", false)
	okID, _ := st.AddSource(ctx, u, store.SourceInput{Kind: "rss", Name: "Good", Config: map[string]string{"url": "https://a.example/f"}})
	badID, _ := st.AddSource(ctx, u, store.SourceInput{Kind: "weather", Name: "Bad", Config: map[string]string{"latitude": "1", "longitude": "1"}})
	wID, _ := st.AddSource(ctx, u, store.SourceInput{Kind: "workout", Config: map[string]string{"url": "https://w.example"}})
	r := &Runner{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Timeout: time.Second,
		Collectors: map[string]Collector{
			"rss":     fakeCollector{items: []store.Item{{ExternalID: "1", Title: "One"}, {ExternalID: "2", Title: "Two"}}},
			"weather": fakeCollector{err: &statusError{503}},
			"workout": unavailable("Not yet."),
		}}
	sources, _ := st.EnabledSources(ctx)
	res := r.RunAll(ctx, sources, 2)
	if len(res) != 3 {
		t.Fatal(len(res))
	}
	again := r.RunOne(ctx, sources[0]) // same items again are not new
	if again.New != 0 {
		t.Errorf("re-run counted %d new", again.New)
	}
	list, _ := st.Sources(ctx, u)
	by := map[int64]store.Source{}
	for _, s := range list {
		by[s.ID] = s
	}
	if s := by[okID]; s.LastStatus != "ok" || s.ItemCount != 2 || s.LatestItem == "" {
		t.Errorf("ok source: %+v", s)
	}
	if s := by[badID]; s.LastStatus != "error" || !strings.Contains(s.LastError, "503") {
		t.Errorf("bad source: %+v", s)
	}
	if s := by[wID]; s.LastStatus != "error" || s.LastError != "Not yet." {
		t.Errorf("workout source: %+v", s)
	}
	if n, _ := st.PruneItems(ctx, time.Now().Add(time.Hour)); n != 2 {
		t.Errorf("pruned %d", n)
	}
}

// reachSeen records how far back each source was asked to look.
type reachSeen struct {
	mu   sync.Mutex
	seen map[string]string
}

func (r *reachSeen) Collect(_ context.Context, src store.Source) ([]store.Item, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen[src.Name] = src.Config["reach"]
	return nil, nil
}

func TestRunnerGivesAFeedItsInterestsReach(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	u, _ := st.CreateUser(ctx, "alice", "", "correct horse battery", false)
	st.AddSource(ctx, u, store.SourceInput{Kind: "search", Name: "Date Nights", Config: map[string]string{"reach": store.ReachWeek}})
	st.AddSource(ctx, u, store.SourceInput{Kind: "rss", Name: "In it", Config: map[string]string{"url": "https://a.example/f", "topic": "Date Nights"}})
	st.AddSource(ctx, u, store.SourceInput{Kind: "rss", Name: "Elsewhere", Config: map[string]string{"url": "https://b.example/f", "topic": "Science"}})
	c := &reachSeen{seen: map[string]string{}}
	r := &Runner{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Timeout: time.Second,
		Collectors: map[string]Collector{"rss": c, "search": c}}
	sources, _ := st.Sources(ctx, u)
	r.RunAll(ctx, sources, 2)
	want := map[string]string{"Date Nights": store.ReachWeek, "In it": store.ReachWeek, "Elsewhere": ""}
	if fmt.Sprint(c.seen) != fmt.Sprint(want) {
		t.Errorf("%v, want %v", c.seen, want)
	}
}
