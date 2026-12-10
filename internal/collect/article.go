package collect

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"golang.org/x/net/html"
	ha "golang.org/x/net/html/atom"
)

// Article is what can be read off a story's own page.
type Article struct {
	Text        string // the story's paragraphs, plain text, blank line between
	Image       string // the lead image (absolute address), if the page names one
	Description string // the page's own one-line summary
}

// MinArticleText is the least text that counts as having found the story,
// rather than a cookie notice or a paywall teaser.
const MinArticleText = 400

const maxArticleText = 15000

// ExtractArticle finds the main text and lead image of a news page.
//
// It looks, in order, at the structured data many news sites embed for
// search engines (schema.org articleBody), then at the page itself: the
// element whose paragraphs hold the most prose wins, the way reader modes
// do it. Navigation, adverts, comments and the like are skipped.
func ExtractArticle(page []byte, pageURL string) Article {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return Article{}
	}
	base, _ := url.Parse(pageURL)
	var a Article
	var ldBody, ldImage string

	var walkHead func(n *html.Node)
	walkHead = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case ha.Meta:
				key := strings.ToLower(attr(n, "property"))
				if key == "" {
					key = strings.ToLower(attr(n, "name"))
				}
				content := strings.TrimSpace(attr(n, "content"))
				switch key {
				case "og:image", "og:image:url", "og:image:secure_url", "twitter:image", "twitter:image:src":
					if a.Image == "" {
						a.Image = absURL(base, content)
					}
				case "og:description", "description", "twitter:description":
					if a.Description == "" {
						a.Description = Text(content)
					}
				}
			case ha.Script:
				if strings.Contains(strings.ToLower(attr(n, "type")), "ld+json") && n.FirstChild != nil {
					body, img := fromLDJSON(n.FirstChild.Data)
					if len(body) > len(ldBody) {
						ldBody = body
					}
					if ldImage == "" {
						ldImage = img
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkHead(c)
		}
	}
	walkHead(doc)
	if a.Image == "" && ldImage != "" {
		a.Image = absURL(base, ldImage)
	}

	text := fromPage(doc)
	if ld := tidyParagraphs(ldBody); len(ld) >= MinArticleText && len(ld) > len(text)*2/3 {
		text = ld // the publisher's own copy is cleaner when it's complete
	}
	a.Text = clipText(text, maxArticleText)
	return a
}

// fromLDJSON pulls articleBody and an image out of a JSON-LD block, which
// may be one object, a list, or an @graph.
func fromLDJSON(raw string) (body, image string) {
	var v any
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &v) != nil {
		return "", ""
	}
	var visit func(v any)
	visit = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, x := range t {
				visit(x)
			}
		case map[string]any:
			if s, ok := t["articleBody"].(string); ok && len(s) > len(body) {
				body = s
			}
			if image == "" {
				image = ldImageURL(t["image"])
			}
			if g, ok := t["@graph"]; ok {
				visit(g)
			}
		}
	}
	visit(v)
	return body, image
}

func ldImageURL(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		if len(t) > 0 {
			return ldImageURL(t[0])
		}
	case map[string]any:
		if s, ok := t["url"].(string); ok {
			return s
		}
	}
	return ""
}

// skipped are elements that never hold the story.
var skipped = map[ha.Atom]bool{
	ha.Script: true, ha.Style: true, ha.Noscript: true, ha.Nav: true, ha.Header: true,
	ha.Footer: true, ha.Aside: true, ha.Form: true, ha.Button: true, ha.Iframe: true,
	ha.Svg: true, ha.Figcaption: true, ha.Select: true, ha.Template: true, ha.Dialog: true,
}

// noise are class or id fragments of page furniture.
var noise = []string{"comment", "related", "recommend", "newsletter", "subscribe", "promo", "advert",
	"sponsor", "share", "social", "footer", "sidebar", "breadcrumb", "cookie", "consent", "popup", "modal",
	"author-bio", "most-read", "trending", "outbrain", "taboola", "paywall", "signup", "byline", "caption",
	"credit", "visually-hidden", "sr-only", "screenreader", "subscription", "upsell", "membership", "offer"}

func isNoise(n *html.Node, holdsStory map[*html.Node]bool) bool {
	if skipped[n.DataAtom] {
		return true
	}
	if holdsStory[n] {
		return false // a layout wrapper whose class happens to say "sidebar"
	}
	if attr(n, "hidden") != "" || strings.EqualFold(attr(n, "aria-hidden"), "true") {
		return true
	}
	role := strings.ToLower(attr(n, "role"))
	if role == "navigation" || role == "complementary" || role == "banner" || role == "contentinfo" {
		return true
	}
	cls := strings.ToLower(attr(n, "class") + " " + attr(n, "id"))
	if strings.Contains(cls, "article-body") || strings.Contains(cls, "story-body") || strings.Contains(cls, "entry-content") {
		return false
	}
	for _, w := range noise {
		if strings.Contains(cls, w) {
			return true
		}
	}
	return false
}

// fromPage scores every element by the prose in the paragraphs directly
// inside it (and half that for its parent), then reads the paragraphs of
// the best one in order.
func fromPage(doc *html.Node) string {
	// Elements wrapping the page's <main> or <article> are never furniture,
	// whatever their class names say.
	holdsStory := map[*html.Node]bool{}
	var mark func(n *html.Node)
	mark = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.DataAtom == ha.Main || n.DataAtom == ha.Article) {
			for a := n; a != nil; a = a.Parent {
				holdsStory[a] = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			mark(c)
		}
	}
	mark(doc)
	score := map[*html.Node]int{}
	inside := map[*html.Node]int{} // all the prose anywhere below a node
	total := 0
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && isNoise(n, holdsStory) {
			return
		}
		if n.Type == html.ElementNode && n.DataAtom == ha.P {
			t := nodeText(n)
			if len(t) >= 40 && linkDensity(n, len(t)) < 0.5 {
				if p := n.Parent; p != nil {
					score[p] += len(t)
					if gp := p.Parent; gp != nil {
						score[gp] += len(t) / 2
					}
				}
				total += len(t)
				for a := n.Parent; a != nil; a = a.Parent {
					inside[a] += len(t)
				}
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	var best *html.Node
	for n, s := range score {
		if best == nil || s > score[best] {
			best = n
		}
	}
	if best == nil {
		return ""
	}
	// Some sites split a story into many small blocks (one per paragraph or
	// two), so no single block wins; climb to the element holding most of
	// the page's prose.
	for inside[best]*10 < total*6 && best.Parent != nil && best.Parent.DataAtom != ha.Body && best.Parent.Type == html.ElementNode {
		best = best.Parent
	}
	var paras []string
	var read func(n *html.Node)
	read = func(n *html.Node) {
		if n.Type == html.ElementNode && isNoise(n, holdsStory) {
			return
		}
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case ha.P, ha.H2, ha.H3, ha.Blockquote, ha.Li:
				t := nodeText(n)
				if t != "" && linkDensity(n, len(t)) < 0.5 && !boilerplate(t) {
					paras = append(paras, t)
				}
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			read(c)
		}
	}
	read(best)
	return strings.Join(paras, "\n\n")
}

// boilerplate catches the stock lines that sit inside article bodies.
func boilerplate(t string) bool {
	if len(t) > 160 {
		return false
	}
	l := strings.ToLower(t)
	if len(t) < 40 && (strings.HasPrefix(l, "published") || strings.HasPrefix(l, "updated")) {
		return true // a dateline that sits in the article body
	}
	for _, w := range []string{"sign up", "subscribe", "newsletter", "advertisement", "read more", "click here",
		"all rights reserved", "follow us", "share this", "related:", "recommended"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && skipped[n.DataAtom] {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		if n.Type == html.ElementNode && n.DataAtom == ha.Br {
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// linkDensity is the share of an element's text that sits inside links:
// high for menus and "related stories" lists.
func linkDensity(n *html.Node, total int) float64 {
	if total == 0 {
		return 0
	}
	linked := 0
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == ha.A {
			linked += len(nodeText(n))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return float64(linked) / float64(total)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// tidyParagraphs normalises text that may hold HTML or odd spacing into
// paragraphs separated by blank lines.
func tidyParagraphs(s string) string {
	s = Text(s)
	var out []string
	for _, p := range strings.Split(s, "\n") {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n\n")
}

// clipText cuts at a paragraph (or failing that, a word) boundary.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := strings.LastIndex(s[:n], "\n\n")
	if cut < n/2 {
		cut = strings.LastIndexByte(s[:n], ' ')
	}
	if cut <= 0 {
		cut = n
	}
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}
