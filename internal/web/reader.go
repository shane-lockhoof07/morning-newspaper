package web

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"ai-newspaper/internal/epub"
	"ai-newspaper/internal/store"
)

// The paper for e-readers: a plain, high-contrast page (no pictures, no
// buttons, large type) for an e-reader's browser, and an EPUB download for
// Kobo, Kindle (Send to Kindle) or any e-book app. Both are made from the
// same chapters.

type chapter struct {
	Title string
	Body  template.HTML // built with epub.Escape
}

func esc(s string) string { return epub.Escape(s) }

// chapters turns an edition into one chapter per section.
func chapters(e *store.Edition, loc *time.Location) []chapter {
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
		out = append(out, chapter{"Front page", template.HTML(front.String())})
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
			out = append(out, chapter{"Your day", template.HTML(b.String())})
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
			out = append(out, chapter{"Your training", template.HTML(b.String())})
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
			out = append(out, chapter{"Your inbox", template.HTML(b.String())})
		case strings.HasPrefix(s.Kind, "news:") && len(s.Articles) > 0:
			if s.Status == "ok" {
				if i := str(s.Content["intro"]); i != "" {
					fmt.Fprintf(&b, "<p class=\"intro\">%s</p>\n", esc(i))
				}
			}
			for i, a := range s.Articles {
				if i > 0 {
					b.WriteString("<hr/>\n")
				}
				fmt.Fprintf(&b, "<h2>%s</h2>\n<p class=\"by\">%s", esc(a.Headline), esc(a.SourceName))
				if !a.PublishedAt.IsZero() {
					fmt.Fprintf(&b, " · %s", esc(when(a.PublishedAt, loc, e.Date)))
				}
				b.WriteString("</p>\n")
				if a.Summary != "" {
					fmt.Fprintf(&b, "<p>%s</p>\n", esc(a.Summary))
				}
				if a.URL != "" {
					fmt.Fprintf(&b, "<p class=\"by\"><a href=\"%s\">Full story</a></p>\n", esc(a.URL))
				}
			}
			out = append(out, chapter{sectionTitle(s.Kind), template.HTML(b.String())})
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

// einkPage is the paper for an e-reader's browser.
func (s *Server) einkPage(w http.ResponseWriter, r *http.Request) {
	e, loc, ok := s.readerEdition(w, r)
	if !ok {
		return
	}
	d, _ := time.Parse("2006-01-02", e.Date)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.pages["eink"].ExecuteTemplate(w, "eink", map[string]any{"Base": s.Base, "Date": d.Format("Monday, January 2, 2006"),
		"ISODate": e.Date, "Chapters": chapters(e, loc)}); err != nil {
		s.Log.Error("render eink", "err", err)
	}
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
	for _, c := range chapters(e, loc) {
		book.Chapters = append(book.Chapters, epub.Chapter{Title: c.Title, Body: string(c.Body)})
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
