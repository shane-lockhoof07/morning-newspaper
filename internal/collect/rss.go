package collect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"ai-newspaper/internal/store"
)

// RSS reads RSS 2.0, RSS 1.0 (RDF) and Atom feeds.
type RSS struct {
	Client *http.Client
	Now    func() time.Time
	// MaxAge drops dated items older than this. Undated items are kept, up
	// to MaxItems, since a feed lists its newest first.
	MaxAge   time.Duration
	MaxItems int
}

var errNotFeed = errors.New("not an RSS or Atom feed")

func (r *RSS) Collect(ctx context.Context, src store.Source) ([]store.Item, error) {
	body, err := get(ctx, r.Client, src.Config["url"], "application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.1")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	maxAge, maxItems := r.MaxAge, r.MaxItems
	if maxAge == 0 {
		maxAge = 48 * time.Hour
	}
	if d := store.Reach(src.Config["reach"]); d > maxAge {
		maxAge = d
	}
	if maxItems == 0 {
		maxItems = 40
	}
	entries, err := ParseFeed(body)
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(src.Config["url"])
	var out []store.Item
	for _, e := range entries {
		if !e.Published.IsZero() && now.Sub(e.Published) > maxAge {
			continue
		}
		link := absURL(base, e.Link)
		id := e.ID
		if id == "" {
			id = link
		}
		if id == "" {
			sum := sha256.Sum256([]byte(e.Title + "\x00" + e.Summary))
			id = "sha256:" + hex.EncodeToString(sum[:12])
		}
		data := map[string]any{"feed": src.Name}
		if t := src.Config["topic"]; t != "" {
			data["topic"] = t
		}
		if e.Author != "" {
			data["author"] = e.Author
		}
		out = append(out, store.Item{ExternalID: id, URL: link, Title: e.Title, Body: e.Summary,
			Data: data, PublishedAt: e.Published, Image: absURL(base, e.Image)})
	}
	// Newest first, so the cap keeps the freshest.
	sort.SliceStable(out, func(i, j int) bool { return out[i].PublishedAt.After(out[j].PublishedAt) })
	if len(out) > maxItems {
		out = out[:maxItems]
	}
	return out, nil
}

func absURL(base *url.URL, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "" // never print javascript: or data: links
	}
	return u.String()
}

// Entry is one feed item, normalised.
type Entry struct {
	ID        string
	Title     string
	Link      string
	Summary   string // plain text
	Author    string
	Published time.Time
	Publisher string // set by aggregators: who actually published the story
	Image     string // a picture offered by the feed
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	Description string `xml:"description"`
	Content     string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	PubDate     string `xml:"pubDate"`
	DCDate      string `xml:"http://purl.org/dc/elements/1.1/ date"`
	Author      string `xml:"author"`
	Creator     string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Source      struct {
		Name string `xml:",chardata"`
		URL  string `xml:"url,attr"`
	} `xml:"source"` // the original publisher, in aggregated feeds such as news searches
	// Bing's news search uses its own elements (case matters: "Source", not "source").
	NewsSource string `xml:"Source"`
	NewsImage  string `xml:"Image"`
	Enclosure  struct {
		URL  string `xml:"url,attr"`
		Type string `xml:"type,attr"`
	} `xml:"enclosure"`
	MediaContent []struct {
		URL    string `xml:"url,attr"`
		Medium string `xml:"medium,attr"`
	} `xml:"http://search.yahoo.com/mrss/ content"`
	MediaThumb struct {
		URL string `xml:"url,attr"`
	} `xml:"http://search.yahoo.com/mrss/ thumbnail"`
}

// image is the picture a feed item offers, if any.
func (it rssItem) image() string {
	if strings.HasPrefix(it.Enclosure.Type, "image/") {
		return strings.TrimSpace(it.Enclosure.URL)
	}
	for _, m := range it.MediaContent {
		if m.Medium == "image" || m.Medium == "" && looksLikeImage(m.URL) {
			return strings.TrimSpace(m.URL)
		}
	}
	if it.MediaThumb.URL != "" {
		return strings.TrimSpace(it.MediaThumb.URL)
	}
	return strings.TrimSpace(it.NewsImage)
}

func looksLikeImage(u string) bool {
	l := strings.ToLower(u)
	if i := strings.IndexByte(l, '?'); i >= 0 {
		l = l[:i]
	}
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp", ".gif"} {
		if strings.HasSuffix(l, ext) {
			return true
		}
	}
	return false
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
}

type atomEntry struct {
	ID        string     `xml:"id"`
	Title     string     `xml:"title"`
	Links     []atomLink `xml:"link"`
	Summary   string     `xml:"summary"`
	Content   string     `xml:"content"`
	Published string     `xml:"published"`
	Updated   string     `xml:"updated"`
	Author    struct {
		Name string `xml:"name"`
	} `xml:"author"`
}

// feedDoc accepts any root element: <rss>, <rdf:RDF> or <feed>.
type feedDoc struct {
	XMLName xml.Name
	Channel struct {
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
	Items   []rssItem   `xml:"item"` // RSS 1.0 puts items beside the channel
	Entries []atomEntry `xml:"entry"`
}

// ParseFeed reads a feed document into entries.
func ParseFeed(body []byte) ([]Entry, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = charsetReader
	var doc feedDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, errNotFeed
	}
	switch strings.ToLower(doc.XMLName.Local) {
	case "rss", "rdf", "feed":
	default:
		return nil, errNotFeed
	}
	var out []Entry
	for _, it := range append(doc.Channel.Items, doc.Items...) {
		summary := it.Description
		if strings.TrimSpace(summary) == "" {
			summary = it.Content
		}
		author := it.Creator
		if author == "" {
			author = it.Author
		}
		pub := ParseDate(it.PubDate)
		if pub.IsZero() {
			pub = ParseDate(it.DCDate)
		}
		publisher := Text(it.Source.Name)
		if publisher == "" {
			publisher = Text(it.NewsSource)
		}
		out = append(out, Entry{ID: strings.TrimSpace(it.GUID), Title: Text(it.Title), Link: strings.TrimSpace(it.Link),
			Summary: Text(summary), Author: Text(author), Published: pub, Publisher: publisher, Image: it.image()})
	}
	for _, e := range doc.Entries {
		link := ""
		for _, l := range e.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = l.Href
				break
			}
		}
		if link == "" && len(e.Links) > 0 {
			link = e.Links[0].Href
		}
		summary := e.Summary
		if strings.TrimSpace(summary) == "" {
			summary = e.Content
		}
		pub := ParseDate(e.Published)
		if pub.IsZero() {
			pub = ParseDate(e.Updated)
		}
		out = append(out, Entry{ID: strings.TrimSpace(e.ID), Title: Text(e.Title), Link: link,
			Summary: Text(summary), Author: Text(e.Author.Name), Published: pub})
	}
	if len(out) == 0 && len(doc.Channel.Items) == 0 && doc.XMLName.Local == "" {
		return nil, errNotFeed
	}
	return out, nil
}

// charsetReader handles the legacy single-byte encodings feeds still use;
// anything else is refused rather than read as garbage.
func charsetReader(charset string, in io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return in, nil
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		b, err := io.ReadAll(in)
		if err != nil {
			return nil, err
		}
		var sb strings.Builder
		for _, c := range b {
			if r, ok := cp1252[c]; ok && strings.Contains(strings.ToLower(charset), "1252") {
				sb.WriteRune(r)
			} else {
				sb.WriteRune(rune(c))
			}
		}
		return strings.NewReader(sb.String()), nil
	}
	return nil, fmt.Errorf("unsupported feed encoding %q", charset)
}

// The 0x80-0x9F range where Windows-1252 differs from Latin-1 (the common ones).
var cp1252 = map[byte]rune{0x80: '€', 0x85: '…', 0x91: '‘', 0x92: '’', 0x93: '“', 0x94: '”', 0x96: '–', 0x97: '—', 0x99: '™'}

var (
	reDropBlocks = regexp.MustCompile(`(?is)<(script|style|noscript|iframe|svg)\b.*?</(script|style|noscript|iframe|svg)\s*>`)
	reParas      = regexp.MustCompile(`(?i)<\s*/\s*(p|div|h[1-6]|blockquote|ul|ol|table|section|article)\s*>`)
	reBreaks     = regexp.MustCompile(`(?i)<\s*(br|/li|/tr)\b[^>]*>`)
	reInline     = regexp.MustCompile(`(?i)<\s*/?\s*(a|b|i|u|em|strong|span|code|small|sub|sup|mark|abbr|cite|q|s|del|ins|font)\b[^>]*>`)
	reTags       = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpaces     = regexp.MustCompile(`[ \t\r\f\v\x{00a0}]+`)
	reNewlines   = regexp.MustCompile(`\s*\n\s*(\n\s*)+`)
)

// Text turns an HTML fragment (or already-plain text) into plain text,
// keeping paragraph breaks.
func Text(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	}
	s = reDropBlocks.ReplaceAllString(s, " ")
	s = reParas.ReplaceAllString(s, "\n\n")
	s = reBreaks.ReplaceAllString(s, "\n")
	s = reInline.ReplaceAllString(s, "")
	s = reTags.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = reSpaces.ReplaceAllString(s, " ")
	s = reNewlines.ReplaceAllString(s, "\n\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

var dateLayouts = []string{
	time.RFC1123Z, time.RFC1123, time.RFC3339, time.RFC3339Nano,
	"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "Mon, 02 Jan 2006 15:04 -0700",
	"Mon, 2 Jan 2006 15:04 -0700", "2 Jan 2006 15:04:05 -0700", "02 Jan 2006 15:04:05 -0700",
	time.RFC822Z, time.RFC822, "Monday, 02-Jan-06 15:04:05 MST",
	"2006-01-02T15:04:05", "2006-01-02T15:04:05Z0700", "2006-01-02 15:04:05", "2006-01-02",
}

// ParseDate tries the date formats feeds use in practice. Zero if none fit.
func ParseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	// "GMT"/"UT" and similar zone names parse as zero-offset zones already;
	// a few feeds also write "+0000 (UTC)".
	if i := strings.Index(s, " ("); i > 0 {
		s = s[:i]
	}
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
