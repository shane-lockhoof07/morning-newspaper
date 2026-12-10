package collect

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

const newsSearch = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>"archaeology" - Google News</title>
<item><title>Bronze Age workshop found under car park - Example Science</title>
<link>https://news.example/rss/articles/abc</link><guid isPermaLink="false">abc</guid>
<pubDate>Tue, 08 Dec 2026 14:00:00 GMT</pubDate>
<description>&lt;a href="https://news.example/rss/articles/abc"&gt;Bronze Age workshop found under car park&lt;/a&gt;&amp;nbsp;&amp;nbsp;&lt;font color="#6f6f6f"&gt;Example Science&lt;/font&gt;</description>
<source url="https://science.example">Example Science</source></item>
<item><title>Old dig - The Times</title><link>https://news.example/rss/articles/old</link><guid>old</guid>
<pubDate>Mon, 30 Nov 2026 14:00:00 GMT</pubDate><source url="https://times.example">The Times</source></item>
</channel></rss>`

func TestSearchCollect(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	var gotQuery url.Values
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		io.WriteString(w, newsSearch)
	}))
	defer ts.Close()
	s := &Search{Client: NewClient(5 * time.Second), Now: func() time.Time { return now },
		URLs: []func(string, string) string{func(q, region string) string {
			return ts.URL + "/search?" + url.Values{"q": {q}, "gl": {region}}.Encode()
		}}}
	items, err := s.Collect(context.Background(), store.Source{Name: "Archaeology",
		Config: map[string]string{"query": "archaeology OR excavation", "region": "GB", "topic": "Archaeology"}})
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery.Get("q") != "archaeology OR excavation" || gotQuery.Get("gl") != "GB" {
		t.Errorf("query %v", gotQuery)
	}
	if len(items) != 1 {
		t.Fatalf("want 1 fresh item, got %d", len(items))
	}
	it := items[0]
	if it.Title != "Bronze Age workshop found under car park" || it.Body != "" ||
		it.Data["publisher"] != "Example Science" || it.Data["topic"] != "Archaeology" {
		t.Errorf("item %+v", it)
	}
	u := GoogleNewsURL("ancient dna", "GB")
	if !strings.Contains(u, "q=ancient+dna+when%3A2d") || !strings.Contains(u, "ceid=GB%3Aen") {
		t.Errorf("google url %s", u)
	}
}

const bingSearch = `<?xml version="1.0" encoding="utf-8" ?><rss version="2.0" xmlns:News="https://www.bing.com:443/news/search?q=x"><channel><title>x - BingNews</title>
<item><title>Medieval fort reveals games and music</title>
<link>http://www.bing.com/news/apiclick.aspx?ref=FexRss&amp;aid=&amp;tid=1&amp;url=https%3a%2f%2fwww.example.com%2fnews%2ffort&amp;c=1&amp;mkt=en-us</link>
<description>Remains of game pieces and musical instruments made it clear.</description>
<pubDate>Tue, 08 Dec 2026 11:00:00 GMT</pubDate><News:Source>Popular Mechanics on MSN</News:Source>
<News:Image>http://www.bing.com/th?id=ORMS.abc&amp;pid=News</News:Image></item>
</channel></rss>`

func TestSearchBingAndFallback(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	var calls []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/bing":
			io.WriteString(w, bingSearch)
		case "/down":
			http.Error(w, "no", http.StatusBadGateway)
		case "/google":
			io.WriteString(w, newsSearch)
		}
	}))
	defer ts.Close()
	at := func(path string) func(string, string) string {
		return func(string, string) string { return ts.URL + path }
	}
	s := &Search{Client: NewClient(5 * time.Second), Now: func() time.Time { return now }, URLs: []func(string, string) string{at("/bing"), at("/google")}}
	items, err := s.Collect(context.Background(), store.Source{Name: "Archaeology", Config: map[string]string{}})
	if err != nil || len(items) != 1 {
		t.Fatalf("bing: %v %d", err, len(items))
	}
	it := items[0]
	if it.URL != "https://www.example.com/news/fort" || it.Data["publisher"] != "Popular Mechanics" ||
		it.Body != "Remains of game pieces and musical instruments made it clear." ||
		it.Image != "http://www.bing.com/th?id=ORMS.abc&pid=News" || len(calls) != 1 {
		t.Errorf("bing item %+v calls %v", it, calls)
	}
	// The first provider failing falls through to the next.
	calls = nil
	s.URLs = []func(string, string) string{at("/down"), at("/google")}
	items, err = s.Collect(context.Background(), store.Source{Name: "Archaeology", Config: map[string]string{}})
	if err != nil || len(items) != 1 || items[0].Data["publisher"] != "Example Science" || len(calls) != 2 {
		t.Fatalf("fallback: %v %+v %v", err, items, calls)
	}
	// Every provider down is an error.
	s.URLs = []func(string, string) string{at("/down")}
	if _, err := s.Collect(context.Background(), store.Source{Name: "A", Config: map[string]string{}}); err == nil {
		t.Fatal("want an error")
	}
	if u := BingNewsURL("ancient dna", "GB"); !strings.Contains(u, "mkt=en-GB") || !strings.Contains(u, "format=rss") {
		t.Errorf("bing url %s", u)
	}
}

func TestFindFeed(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			io.WriteString(w, `<!doctype html><html><head><title>Site</title>
				<link rel="stylesheet" href="/s.css">
				<link rel='alternate' type='application/rss+xml' title='Feed' href='/news/rss.xml?a=1&amp;b=2'>
				</head><body>hi</body></html>`)
		case "/news/rss.xml":
			if r.URL.RawQuery != "a=1&b=2" {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, rss2)
		case "/blog/", "/blog":
			io.WriteString(w, `<html><head></head><body>no links</body></html>`)
		case "/blog/feed", "/feed":
			if r.URL.Path == "/feed" {
				io.WriteString(w, rss2)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c := NewClient(5 * time.Second)
	ctx := context.Background()
	if got, err := FindFeed(ctx, c, ts.URL+"/"); err != nil || got != ts.URL+"/news/rss.xml?a=1&b=2" {
		t.Fatalf("from header link: %q %v", got, err)
	}
	if got, err := FindFeed(ctx, c, ts.URL+"/news/rss.xml?a=1&b=2"); err != nil || got != ts.URL+"/news/rss.xml?a=1&b=2" {
		t.Fatalf("a feed is kept: %q %v", got, err)
	}
	if got, err := FindFeed(ctx, c, ts.URL+"/blog"); err != nil || got != ts.URL+"/feed" {
		t.Fatalf("usual path: %q %v", got, err)
	}
}

func TestFindFeedNone(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			io.WriteString(w, `<html>nothing</html>`)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()
	_, err := FindFeed(context.Background(), NewClient(5*time.Second), ts.URL+"/")
	if !errors.Is(err, ErrNoFeedFound) || !strings.Contains(Explain(err), "No news feed found") {
		t.Fatal(err)
	}
}
