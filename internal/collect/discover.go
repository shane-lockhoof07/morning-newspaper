package collect

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	reLinkTag = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	reAttr    = regexp.MustCompile(`(?is)\b(rel|type|href)\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)`)
)

// ErrNoFeedFound means the address was a web page, but no feed was listed on
// it or found at the usual places.
var ErrNoFeedFound = errors.New("no feed found on that site")

// FindFeed turns whatever the reader pasted (a site's home page or the feed
// itself) into a feed address. A feed is returned as it is. A page is
// searched for the feed links sites put in their header; failing that, the
// usual feed paths of the site are tried.
func FindFeed(ctx context.Context, c *http.Client, raw string) (string, error) {
	body, err := get(ctx, c, raw, "application/rss+xml, application/atom+xml, text/html;q=0.9, */*;q=0.1")
	if err != nil {
		return "", err
	}
	if _, err := ParseFeed(body); err == nil {
		return raw, nil
	}
	base, _ := url.Parse(raw)
	var candidates []string
	for _, tag := range reLinkTag.FindAllString(string(body), 50) {
		a := map[string]string{}
		for _, m := range reAttr.FindAllStringSubmatch(tag, -1) {
			a[strings.ToLower(m[1])] = html.UnescapeString(strings.Trim(m[2], `"'`))
		}
		t := strings.ToLower(a["type"])
		if strings.Contains(strings.ToLower(a["rel"]), "alternate") && (strings.Contains(t, "rss") || strings.Contains(t, "atom")) {
			if u := absURL(base, a["href"]); u != "" {
				candidates = append(candidates, u)
			}
		}
	}
	for _, p := range []string{"/feed", "/rss", "/feed.xml", "/rss.xml", "/atom.xml", "/index.xml", "/feeds/posts/default"} {
		if u := absURL(base, p); u != "" {
			candidates = append(candidates, u)
		}
	}
	seen := map[string]bool{}
	for _, u := range candidates {
		if seen[u] || len(seen) >= 8 {
			continue
		}
		seen[u] = true
		b, err := get(ctx, c, u, "application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.1")
		if err != nil {
			continue
		}
		if entries, err := ParseFeed(b); err == nil && len(entries) > 0 {
			return u, nil
		}
	}
	return "", ErrNoFeedFound
}
