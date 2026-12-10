package collect

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

var storyParas = []string{
	"Archaeologists working ahead of a wind farm have found a Bronze Age workshop with dozens of moulds for casting axes and spearheads.",
	"The site, on a low ridge above the river, was used for at least two centuries, according to radiocarbon dates from charcoal in the hearths.",
	"Excavation director Jane Example said the finds change what is known about metalworking in the region, which had been thought to rely on imports.",
	"The team will spend the winter cataloguing the finds before a public open day next spring.",
}

func storyPage(withLD bool) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><title>Workshop found</title>
<meta property="og:image" content="/img/lead.jpg"><meta name="description" content="A Bronze Age workshop.">`)
	if withLD {
		b.WriteString(`<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"WebPage"},
{"@type":"NewsArticle","headline":"Workshop","image":{"url":"https://cdn.example/ld.jpg"},"articleBody":"` + strings.Join(storyParas, `\n`) + `"}]}</script>`)
	}
	b.WriteString(`</head><body>
<nav><p>Home News Science Culture Sport Weather and a long enough menu line to count as text</p></nav>
<div class="layout"><article><div class="article-body">`)
	for _, p := range storyParas {
		b.WriteString("<p>" + p + "</p>\n")
	}
	b.WriteString(`<p>Sign up for our newsletter</p></div>
<div class="related-stories"><p><a href="/a">Another story that is about something else entirely and long</a></p></div>
</article><aside><p>Most read: a story about something unrelated to all of this, long enough to count</p></aside></div>
<footer><p>Copyright Example News. All rights reserved. Long footer text about the company and its policies.</p></footer>
</body></html>`)
	return b.String()
}

func TestExtractArticle(t *testing.T) {
	for _, ld := range []bool{false, true} {
		a := ExtractArticle([]byte(storyPage(ld)), "https://news.example/science/workshop")
		want := strings.Join(storyParas, "\n\n")
		if a.Text != want {
			t.Errorf("ld=%v text:\n%s", ld, a.Text)
		}
		if a.Image != "https://news.example/img/lead.jpg" || a.Description != "A Bronze Age workshop." {
			t.Errorf("ld=%v image %q description %q", ld, a.Image, a.Description)
		}
	}
	if a := ExtractArticle([]byte(`<html><body><p>Too short.</p></body></html>`), "https://x.example/"); a.Text != "" {
		t.Errorf("short page %q", a.Text)
	}
}

func TestReaderFillsStories(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/story":
			io.WriteString(w, storyPage(false))
		case "/thin":
			io.WriteString(w, `<html><head><meta property="og:image" content="https://cdn.example/thin.jpg"></head><body><p>Subscribe to read.</p></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	st := newStore(t)
	ctx := context.Background()
	uid, _ := st.CreateUser(ctx, "alice", "", "correct horse battery", false)
	src, err := st.AddSource(ctx, uid, store.SourceInput{Kind: "rss", Name: "Feed", Config: map[string]string{"url": "https://feed.example/rss"}})
	if err != nil {
		t.Fatal(err)
	}
	fresh := time.Now().Add(-time.Hour)
	long := strings.Repeat("Already the whole story. ", 80)
	if _, err := st.SaveItems(ctx, src, []store.Item{
		{ExternalID: "a", URL: ts.URL + "/story", Title: "Workshop", Body: "Short teaser.", PublishedAt: fresh, Image: "https://cdn.example/feed.jpg"},
		{ExternalID: "b", URL: ts.URL + "/thin", Title: "Paywalled", Body: "Teaser.", PublishedAt: fresh},
		{ExternalID: "c", URL: ts.URL + "/missing", Title: "Gone", PublishedAt: fresh, Image: "https://cdn.example/c.jpg"},
		{ExternalID: "d", URL: ts.URL + "/never", Title: "Full feed", Body: long, PublishedAt: fresh},
	}); err != nil {
		t.Fatal(err)
	}
	rd := NewReader(NewClient(5*time.Second), slog.New(slog.NewTextHandler(io.Discard, nil)))
	read, failed := rd.Run(ctx, st, []int64{src})
	if read != 1 || failed != 2 {
		t.Fatalf("read %d failed %d", read, failed)
	}
	items, err := st.ItemsForEdition(ctx, uid, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.DigestItem{}
	for _, it := range items {
		got[it.Title] = it
	}
	if w := got["Workshop"]; !strings.HasPrefix(w.Story(), storyParas[0]) || w.Image != ts.URL+"/img/lead.jpg" {
		t.Errorf("workshop: %q %q", w.Story(), w.Image)
	}
	if p := got["Paywalled"]; p.Story() != "Teaser." || p.Image != "https://cdn.example/thin.jpg" {
		t.Errorf("paywalled: %q %q", p.Story(), p.Image)
	}
	if g := got["Gone"]; g.Image != "https://cdn.example/c.jpg" {
		t.Errorf("gone keeps the feed's picture: %q", g.Image)
	}
	// Tried once: a second run reads nothing, and collecting again keeps the text.
	if read, failed := rd.Run(ctx, st, []int64{src}); read+failed != 0 {
		t.Errorf("second run read %d failed %d", read, failed)
	}
	st.SaveItems(ctx, src, []store.Item{{ExternalID: "a", URL: ts.URL + "/story", Title: "Workshop", Body: "Short teaser.", PublishedAt: fresh, Image: "https://cdn.example/other.jpg"}})
	items, _ = st.ItemsForEdition(ctx, uid, time.Now().Add(-24*time.Hour))
	for _, it := range items {
		if it.Title == "Workshop" && (!strings.HasPrefix(it.Story(), storyParas[0]) || it.Image != ts.URL+"/img/lead.jpg") {
			t.Errorf("recollect lost the story: %q %q", it.Story(), it.Image)
		}
	}
}
