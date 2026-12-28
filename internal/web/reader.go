package web

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"ai-newspaper/internal/epub"
	"ai-newspaper/internal/logic"
	"ai-newspaper/internal/store"
)

// The paper for e-readers: a plain, high-contrast page (no pictures, no
// buttons, large type) for an e-reader's browser, and an EPUB download for
// Kobo, Kindle (Send to Kindle) or any e-book app. Both are made from the
// same chapters.

type chapter struct {
	Title string
	Body  template.HTML // built with epub.Escape
	File  string        // its file in the book: "" for c1, c2… by position
	Parts []epub.Part
}

func esc(s string) string { return epub.Escape(s) }

// storiesFile is the book's chapter of full stories.
const storiesFile = "stories"

// fullStory is a story printed whole at the back.
type fullStory struct {
	a       store.Article
	text    string
	chapter int // index of the chapter it was summarised in
	section string
}

// chapters turns an edition into one chapter per section. A news story
// whose page was read (texts, by article id) is printed whole in a last
// chapter, linked both ways from its summary: an old e-reader's browser
// often can't open the publisher's site. inBook makes the links point
// between the book's files; otherwise they point within one page. img
// gives the address of an article's black-and-white picture; with it, each
// news section shows its first story that has one. nil shows none.
func chapters(e *store.Edition, loc *time.Location, texts map[int64]string, inBook bool, img func(articleID int64) string) []chapter {
	link := func(chapter int, file, anchor string) string {
		if !inBook {
			return "#" + anchor
		}
		if file == "" {
			file = fmt.Sprintf("c%d", chapter+1)
		}
		return file + ".xhtml#" + anchor
	}
	var full []fullStory
	var out []chapter
	var front strings.Builder
	for _, s := range e.Sections {
		if s.Kind == "briefing" && s.Status == "ok" {
			fmt.Fprintf(&front, "<h2>%s</h2>\n<p>%s</p>\n", esc(str(s.Content["headline"])), esc(str(s.Content["body"])))
		}
	}
	for _, s := range e.Sections {
		if s.Kind != "weather" {
			continue
		}
		places, _ := s.Content["places"].([]any)
		for _, p := range places {
			pm, _ := p.(map[string]any)
			deg := "°"
			if u, ok := pm["units"].(map[string]any); ok && str(u["temperature"]) != "" {
				deg = str(u["temperature"])
			}
			today, _ := pm["today"].(map[string]any)
			fmt.Fprintf(&front, "<p><span class=\"when\">%s:</span> %s, high %s%s, low %s%s",
				esc(str(pm["place"])), esc(str(today["condition"])), num(today["high"]), esc(deg), num(today["low"]), esc(deg))
			if rc := num(today["rain_chance"]); rc != "" && rc != "0" {
				fmt.Fprintf(&front, ", %s%% chance of rain", rc)
			}
			front.WriteString(".")
			if tm, ok := pm["tomorrow"].(map[string]any); ok {
				fmt.Fprintf(&front, " Tomorrow: %s, %s%s / %s%s.", esc(str(tm["condition"])), num(tm["high"]), esc(deg), num(tm["low"]), esc(deg))
			}
			front.WriteString("</p>\n")
		}
	}
	if front.Len() > 0 {
		out = append(out, chapter{Title: "Front page", Body: template.HTML(front.String())})
	}
	for _, s := range e.Sections {
		var b strings.Builder
		switch {
		case s.Kind == "calendar":
			days, _ := s.Content["days"].([]any)
			for _, d := range days {
				dm, _ := d.(map[string]any)
				fmt.Fprintf(&b, "<h2>%s</h2>\n", esc(dayLabel(str(dm["date"]), e.Date)))
				evs, _ := dm["events"].([]any)
				if len(evs) == 0 {
					b.WriteString("<p>Nothing on the calendar.</p>\n")
					continue
				}
				b.WriteString("<ul>\n")
				for _, ev := range evs {
					em, _ := ev.(map[string]any)
					fmt.Fprintf(&b, "<li><span class=\"when\">%s</span> %s", esc(str(em["time"])), esc(str(em["title"])))
					if l := str(em["location"]); l != "" {
						fmt.Fprintf(&b, " <span class=\"by\">(%s)</span>", esc(l))
					}
					b.WriteString("</li>\n")
				}
				b.WriteString("</ul>\n")
			}
			out = append(out, chapter{Title: "Your day", Body: template.HTML(b.String())})
		case s.Kind == "training":
			sessions, _ := s.Content["sessions"].([]any)
			if len(sessions) == 0 {
				b.WriteString("<p>Nothing planned today.</p>\n")
			}
			for _, se := range sessions {
				sm, _ := se.(map[string]any)
				fmt.Fprintf(&b, "<h2>%s</h2>\n", esc(str(sm["title"])))
				var facts []string
				for _, k := range []string{"time", "details"} {
					if f := str(sm[k]); f != "" {
						facts = append(facts, f)
					}
				}
				if len(facts) > 0 {
					fmt.Fprintf(&b, "<p class=\"by\">%s</p>\n", esc(strings.Join(facts, " · ")))
				}
				if steps, _ := sm["steps"].([]any); len(steps) > 0 {
					b.WriteString("<ul>\n")
					for _, st := range steps {
						fmt.Fprintf(&b, "<li>%s</li>\n", esc(str(st)))
					}
					b.WriteString("</ul>\n")
				}
			}
			out = append(out, chapter{Title: "Your training", Body: template.HTML(b.String())})
		case s.Kind == "mail":
			if s.Status == "ok" {
				if i := str(s.Content["intro"]); i != "" {
					fmt.Fprintf(&b, "<p class=\"intro\">%s</p>\n", esc(i))
				}
			}
			if len(s.Articles) == 0 {
				b.WriteString("<p>Nothing new.</p>\n")
			}
			b.WriteString("<ul>\n")
			for _, a := range s.Articles {
				fmt.Fprintf(&b, "<li><span class=\"when\">%s</span>: %s", esc(a.SourceName), esc(a.Headline))
				if a.Summary != "" {
					fmt.Fprintf(&b, "<br/>%s", esc(a.Summary))
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</ul>\n")
			out = append(out, chapter{Title: "Your inbox", Body: template.HTML(b.String())})
		case strings.HasPrefix(s.Kind, "news:") && len(s.Articles) > 0:
			if s.Status == "ok" {
				if i := str(s.Content["intro"]); i != "" {
					fmt.Fprintf(&b, "<p class=\"intro\">%s</p>\n", esc(i))
				}
			}
			pictured := false
			for i, a := range s.Articles {
				if i > 0 {
					b.WriteString("<hr/>\n")
				}
				fmt.Fprintf(&b, "<h2 id=\"a%d\">%s</h2>\n<p class=\"by\">%s", a.ID, esc(a.Headline), esc(a.SourceName))
				if !a.PublishedAt.IsZero() {
					fmt.Fprintf(&b, " · %s", esc(when(a.PublishedAt, loc, e.Date)))
				}
				b.WriteString("</p>\n")
				if img != nil && !pictured && a.Image != "" {
					pictured = true
					fmt.Fprintf(&b, "<p class=\"pic\"><img src=\"%s\" alt=\"\"/></p>\n", esc(img(a.ID)))
				}
				if a.Summary != "" {
					fmt.Fprintf(&b, "<p>%s</p>\n", esc(a.Summary))
				}
				if t := texts[a.ID]; t != "" {
					fmt.Fprintf(&b, "<p class=\"by\"><a href=\"%s\">Read the full story</a></p>\n", esc(link(0, storiesFile, fmt.Sprintf("f%d", a.ID))))
					full = append(full, fullStory{a, t, len(out), sectionTitle(s.Kind)})
				} else if a.URL != "" {
					fmt.Fprintf(&b, "<p class=\"by\">Summary only. <a href=\"%s\" rel=\"noreferrer\">Full story on the website</a></p>\n", esc(a.URL))
				}
			}
			out = append(out, chapter{Title: sectionTitle(s.Kind), Body: template.HTML(b.String())})
		}
	}
	if len(full) > 0 {
		var b strings.Builder
		var parts []epub.Part
		for i, f := range full {
			if i > 0 {
				b.WriteString("<hr/>\n")
			}
			anchor := fmt.Sprintf("f%d", f.a.ID)
			parts = append(parts, epub.Part{Title: f.a.Headline, Anchor: anchor})
			fmt.Fprintf(&b, "<h2 id=\"%s\">%s</h2>\n<p class=\"by\">%s", anchor, esc(f.a.Headline), esc(f.a.SourceName))
			if !f.a.PublishedAt.IsZero() {
				fmt.Fprintf(&b, " · %s", esc(when(f.a.PublishedAt, loc, e.Date)))
			}
			b.WriteString("</p>\n")
			for _, p := range paragraphs(f.text) {
				fmt.Fprintf(&b, "<p>%s</p>\n", esc(p))
			}
			fmt.Fprintf(&b, "<p class=\"by\"><a href=\"%s\">Back to %s</a>", esc(link(f.chapter, "", fmt.Sprintf("a%d", f.a.ID))), esc(f.section))
			if f.a.URL != "" {
				fmt.Fprintf(&b, " · <a href=\"%s\" rel=\"noreferrer\">On the website</a>", esc(f.a.URL))
			}
			b.WriteString("</p>\n")
		}
		out = append(out, chapter{Title: "Full stories", Body: template.HTML(b.String()), File: storiesFile, Parts: parts})
	}
	return out
}

// paragraphs splits a story's plain text (a blank line between
// paragraphs) into paragraphs.
func paragraphs(text string) []string {
	var out []string
	for _, p := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// readerEdition loads the edition for an e-reader page or download.
func (s *Server) readerEdition(w http.ResponseWriter, r *http.Request) (*store.Edition, *time.Location, bool) {
	ctx := r.Context()
	u := userFrom(ctx)
	loc := s.readerLoc(ctx, u.ID)
	date := r.PathValue("date")
	if date == "" || date == "today" {
		date = time.Now().In(loc).Format("2006-01-02")
		if _, err := s.Store.EditionByDate(ctx, u.ID, date); err == store.ErrNotFound {
			if dates, _ := s.Store.EditionDates(ctx, u.ID, 1); len(dates) > 0 {
				date = dates[0]
			}
		}
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		http.NotFound(w, r)
		return nil, nil, false
	}
	e, err := s.Store.EditionByDate(ctx, u.ID, date)
	if err == store.ErrNotFound {
		http.NotFound(w, r)
		return nil, nil, false
	}
	if err != nil {
		s.fail(w, r, err)
		return nil, nil, false
	}
	return e, loc, true
}

// storyTexts loads the full stories for the e-reader versions. Without
// them the paper is still whole, with summaries, so a failure is only
// logged.
func (s *Server) storyTexts(r *http.Request, e *store.Edition) map[int64]string {
	texts, err := s.Store.StoryTexts(r.Context(), userFrom(r.Context()).ID, e.ID)
	if err != nil {
		s.Log.Error("load full stories", "edition", e.Date, "err", err)
	}
	return texts
}

// einkPage is the paper for an e-reader's browser.
func (s *Server) einkPage(w http.ResponseWriter, r *http.Request) {
	e, loc, ok := s.readerEdition(w, r)
	if !ok {
		return
	}
	d, _ := time.Parse("2006-01-02", e.Date)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Through an e-reader link the page's links keep to it; signed in, they
	// lead to the rest of the paper too.
	epubURL, fullURL := s.Base+"/editions/"+e.Date+"/epub", s.Base+"/"
	img := func(id int64) string { return fmt.Sprintf("%s/img/%d/bw", s.Base, id) }
	prefix, edition := s.Base, e.Date
	if token, ok := r.Context().Value(readerTokenKey{}).(string); ok {
		epubURL, fullURL = s.Base+"/r/"+token+"/editions/"+e.Date+"/epub", ""
		img = func(id int64) string { return fmt.Sprintf("%s/r/%s/img/%d", s.Base, token, id) }
		prefix, edition = s.Base+"/r/"+token, ""
	}
	times, err := s.Store.PictureTimes(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.Log.Error("load pictures", "err", err)
	}
	pics := pictureURLs(prefix, times)
	if s.ImageClient == nil {
		img = nil
	}
	chs := chapters(e, loc, s.storyTexts(r, e), false, img)
	storiesAt := false
	for _, c := range chs {
		storiesAt = storiesAt || c.File == storiesFile
	}
	if err := s.pages["eink"].ExecuteTemplate(w, "eink", map[string]any{"Base": s.Base, "Date": d.Format("Monday, January 2, 2006"),
		"EpubURL": epubURL, "FullURL": fullURL, "Masthead": pics["masthead"], "Cover": pics["cover"], "Chapters": chs,
		"Puzzles": s.einkPuzzles(r, e.Date), "Logic": s.einkLogic(r, e.Date), "PuzzleURL": prefix + "/puzzles/", "Edition": edition, "StoriesAt": storiesAt}); err != nil {
		s.Log.Error("render eink", "err", err)
	}
}

// einkPuzzles are the edition's day's crosswords, for the e-reader page, or
// none if puzzles are off. A failure only leaves them out.
func (s *Server) einkPuzzles(r *http.Request, date string) []*puzzleView {
	ctx := r.Context()
	if set, err := s.Store.PuzzleSettings(ctx); err != nil || !set.Enabled {
		return nil
	}
	ps, err := s.Store.PuzzlesFor(ctx, userFrom(ctx).ID, date, 2)
	if err != nil {
		s.Log.Error("load puzzles", "err", err)
		return nil
	}
	var out []*puzzleView
	for i := range ps {
		v, err := s.newPuzzleView(&ps[i], r.URL.Query().Get("check") == ps[i].Kind)
		if err != nil {
			s.Log.Error("puzzle view", "puzzle", ps[i].ID, "err", err)
			continue
		}
		out = append(out, v)
	}
	return out
}

// einkLogic are the day's logic puzzles, in the same way.
func (s *Server) einkLogic(r *http.Request, date string) []*logicView {
	ctx := r.Context()
	if set, err := s.Store.PuzzleSettings(ctx); err != nil || !set.Enabled {
		return nil
	}
	ps, err := s.Store.LogicFor(ctx, userFrom(ctx).ID, date, puzzlesADay)
	if err != nil {
		s.Log.Error("load logic puzzles", "err", err)
		return nil
	}
	var out []*logicView
	for i := range ps {
		if ps[i].Type == logic.Untangle { // needs dragging: another kind comes along for it
			continue
		}
		v, err := newLogicView(&ps[i], r.URL.Query().Get("check") == ps[i].Slot)
		if err != nil {
			s.Log.Error("logic puzzle view", "puzzle", ps[i].ID, "err", err)
			continue
		}
		out = append(out, v)
	}
	return out
}

// epubDownload is the paper as an e-book.
func (s *Server) epubDownload(w http.ResponseWriter, r *http.Request) {
	e, loc, ok := s.readerEdition(w, r)
	if !ok {
		return
	}
	u := userFrom(r.Context())
	d, _ := time.Parse("2006-01-02", e.Date)
	book := epub.Book{ID: "urn:morning-edition:" + u.ID + ":" + e.Date, Title: "The Morning Edition, " + d.Format("January 2, 2006"),
		Author: "The Morning Edition", Date: d}
	if cover, _, err := s.Store.Picture(r.Context(), u.ID, "cover"); err == nil {
		book.Cover = cover
	} else if !errors.Is(err, store.ErrNotFound) {
		s.Log.Error("load cover", "err", err)
	}
	for _, c := range chapters(e, loc, s.storyTexts(r, e), true, nil) {
		book.Chapters = append(book.Chapters, epub.Chapter{Title: c.Title, Body: string(c.Body), File: c.File, Parts: c.Parts})
	}
	b, err := book.Write()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/epub+zip")
	w.Header().Set("Content-Disposition", `attachment; filename="morning-edition-`+e.Date+`.epub"`)
	w.Write(b)
}
