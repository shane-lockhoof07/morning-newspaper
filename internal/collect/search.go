package collect

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"ai-newspaper/internal/store"
)

// Search finds news for an interest the reader described, from any
// publisher, through a news search that answers in RSS. Each story keeps
// the name of the publisher that wrote it, so the reader learns who covers
// what they like.
type Search struct {
	Client *http.Client
	Now    func() time.Time
	// URLs are the search providers, tried in order until one returns fresh
	// stories. By default Bing News (it links to the article itself, with a
	// summary and a picture) and then Google News (headlines only: its links
	// go through Google, so the story's text can't be read).
	URLs     []func(query, region string) string
	MaxItems int
}

// BingNewsURL is Bing News' search feed (newest first, past week; the
// collector keeps only the last two days).
func BingNewsURL(query, region string) string {
	if region == "" {
		region = "US"
	}
	v := url.Values{}
	v.Set("q", query)
	v.Set("format", "rss")
	v.Set("mkt", "en-"+region)
	v.Set("qft", `sortbydate="1" interval="8"`)
	return "https://www.bing.com/news/search?" + v.Encode()
}

// GoogleNewsURL is Google News' search feed for the last two days.
func GoogleNewsURL(query, region string) string {
	if region == "" {
		region = "US"
	}
	v := url.Values{}
	v.Set("q", query+" when:2d")
	v.Set("hl", "en-"+region)
	v.Set("gl", region)
	v.Set("ceid", region+":en")
	return "https://news.google.com/rss/search?" + v.Encode()
}

func (s *Search) Collect(ctx context.Context, src store.Source) ([]store.Item, error) {
	providers := s.URLs
	if len(providers) == 0 {
		providers = []func(string, string) string{BingNewsURL, GoogleNewsURL}
	}
	query := strings.TrimSpace(src.Config["query"])
	if query == "" {
		query = src.Name
	}
	var firstErr error
	for _, build := range providers {
		items, err := s.collect(ctx, src, build(query, src.Config["region"]))
		if err == nil && len(items) > 0 {
			return items, nil
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, firstErr // nil: the search worked, there just was no news
}

func (s *Search) collect(ctx context.Context, src store.Source, address string) ([]store.Item, error) {
	body, err := get(ctx, s.Client, address, "application/rss+xml, application/xml;q=0.9, */*;q=0.1")
	if err != nil {
		return nil, err
	}
	entries, err := ParseFeed(body)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	maxItems := s.MaxItems
	if maxItems == 0 {
		maxItems = 30
	}
	topic := src.Config["topic"]
	if topic == "" {
		topic = src.Name
	}
	maxAge := max(48*time.Hour, store.Reach(src.Config["reach"]))
	var out []store.Item
	for _, e := range entries {
		if !e.Published.IsZero() && now.Sub(e.Published) > maxAge {
			continue
		}
		link := absURL(nil, unwrapLink(e.Link))
		if link == "" || e.Title == "" {
			continue
		}
		publisher := strings.TrimSpace(strings.TrimSuffix(e.Publisher, " on MSN"))
		title := e.Title
		summary := e.Summary
		if e.Publisher != "" {
			// Google's results append " - Publisher" to every headline, and
			// their "summary" is just the headline and publisher again.
			if t := strings.TrimSpace(strings.TrimSuffix(title, " - "+e.Publisher)); t != title {
				title, summary = t, ""
			}
		}
		id := e.ID
		if id == "" {
			id = link
		}
		data := map[string]any{"feed": src.Name, "topic": topic}
		if publisher != "" {
			data["publisher"] = publisher
		}
		out = append(out, store.Item{ExternalID: id, URL: link, Title: title, Body: summary, Data: data,
			PublishedAt: e.Published, Image: absURL(nil, e.Image)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PublishedAt.After(out[j].PublishedAt) })
	if len(out) > maxItems {
		out = out[:maxItems]
	}
	return out, nil
}

// unwrapLink returns the article's own address from a search engine's
// click-tracking link (Bing puts it in the "url" parameter), so the story
// can be read and the reader's click doesn't go through the search engine.
func unwrapLink(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return link
	}
	host := strings.ToLower(u.Hostname())
	if (host == "www.bing.com" || host == "bing.com") && strings.HasSuffix(strings.ToLower(u.Path), "/apiclick.aspx") {
		if real := u.Query().Get("url"); strings.HasPrefix(real, "http://") || strings.HasPrefix(real, "https://") {
			return real
		}
	}
	return link
}
