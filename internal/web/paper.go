package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/store"
)

type editionView struct {
	Edition      *store.Edition
	Today        string // the reader's local date
	IsToday      bool
	Loc          *time.Location
	PlainOnly    bool // some AI sections were filled without AI
	AIConfigured bool
	SourceCount  int
	Dates        []string

	Pending      bool           // the AI is writing right now
	Failed       int            // sections the AI couldn't write
	FailReason   string         // the first failure, in plain words
	CloudOffered bool           // the reader may regenerate with the cloud
	Briefing     *store.Section // the front page, when written
	Writers      []string       // who wrote this paper, for the footer
	NoNews       bool           // the reader has no news sources yet
	TodayExists  bool           // there's a paper for the reader's today
	IsHome       bool           // shown as the home page
	DateLabel    string         // the paper's date, "Wednesday, December 9"
	SenderHidden bool           // a sender was just hidden
	Puzzles      []puzzleLink   // the day's puzzles
}

// readerLoc is the reader's time zone (UTC if unset or unknown).
func (s *Server) readerLoc(ctx context.Context, userID string) *time.Location {
	if p, err := s.Store.Prefs(ctx, userID); err == nil {
		if loc, err := time.LoadLocation(p.Timezone); err == nil {
			return loc
		}
	}
	return time.UTC
}

// home shows today's paper, or the latest one with a note, or how to start.
func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	loc := s.readerLoc(ctx, u.ID)
	today := time.Now().In(loc).Format("2006-01-02")
	date := today
	if _, err := s.Store.EditionByDate(ctx, u.ID, today); err == store.ErrNotFound {
		dates, err := s.Store.EditionDates(ctx, u.ID, 1)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(dates) == 0 {
			srcs, err := s.Store.Sources(ctx, u.ID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			busy := s.jobs.busy(u.ID)
			refresh := 0
			if busy {
				refresh = 5
			}
			s.render(w, r, "home", http.StatusOK, view{Title: "Today", Refresh: refresh,
				Notice: notices[r.URL.Query().Get("saved")], Data: map[string]any{"SourceCount": len(srcs), "Busy": busy}})
			return
		}
		date = dates[0]
	}
	s.showEdition(w, r, date, today, loc)
}

func (s *Server) editionPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loc := s.readerLoc(ctx, userFrom(ctx).ID)
	date := r.PathValue("date")
	if _, err := time.Parse("2006-01-02", date); err != nil {
		http.NotFound(w, r)
		return
	}
	s.showEdition(w, r, date, time.Now().In(loc).Format("2006-01-02"), loc)
}

func (s *Server) showEdition(w http.ResponseWriter, r *http.Request, date, today string, loc *time.Location) {
	ctx := r.Context()
	u := userFrom(ctx)
	e, err := s.Store.EditionByDate(ctx, u.ID, date)
	if err == store.ErrNotFound {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ai, err := s.Store.AISettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	prefs, err := s.Store.Prefs(ctx, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := editionView{Edition: e, Today: today, IsToday: date == today, Loc: loc,
		AIConfigured: ai.LocalURL != "" && ai.LocalModel != "",
		CloudOffered: ai.CloudConfigured() && prefs.CloudMode != "off", SenderHidden: r.URL.Query().Get("hidden") == "1"}
	v.TodayExists = v.IsToday
	if !v.IsToday {
		_, err := s.Store.EditionByDate(ctx, u.ID, today)
		v.TodayExists = err == nil
	}
	v.IsHome = r.URL.Path == s.Base+"/"
	if d, err := time.Parse("2006-01-02", date); err == nil {
		v.DateLabel = d.Format("Monday, January 2")
	}
	if srcs, err := s.Store.Sources(ctx, u.ID); err == nil {
		v.NoNews = true
		for _, src := range srcs {
			if src.Kind == "rss" || src.Kind == "search" {
				v.NoNews = false
			}
		}
	}
	links, err := s.puzzleLinks(ctx, u.ID, date, puzzlesADay)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, day := range links {
		v.Puzzles = append(v.Puzzles, day...)
	}
	writers := map[string]bool{}
	for i, sec := range e.Sections {
		if !sec.NeedsAI {
			continue
		}
		switch sec.Status {
		case "fallback":
			if sec.Kind != "briefing" {
				v.PlainOnly = true
			}
		case "pending":
			v.Pending = true
		case "failed":
			v.Failed++
			if v.FailReason == "" {
				v.FailReason = sec.Error
			}
		case "ok":
			if sec.Kind == "briefing" {
				v.Briefing = &e.Sections[i]
			}
			wr := sec.Model + " on your own computer"
			if sec.Provider == "cloud" {
				wr = sec.Model + " in the cloud"
			}
			if !writers[wr] {
				writers[wr] = true
				v.Writers = append(v.Writers, wr)
			}
		}
	}
	v.Pending = v.Pending || s.jobs.busy(u.ID)
	refresh := 0
	if v.Pending {
		refresh = 10
	}
	d, _ := time.Parse("2006-01-02", date)
	s.render(w, r, "edition", http.StatusOK, view{Title: d.Format("January 2"), Dateline: d.Format("Monday, January 2, 2006"),
		Notice: notices[r.URL.Query().Get("saved")], Refresh: refresh, Data: v})
}

// queueWait is how long a call for a job started with a button may stay in
// model-hub's queue. The job's own time limit can make it shorter.
const queueWait = 20 * time.Minute

// writeInBackground starts the AI pass over the reader's edition.
func (s *Server) writeInBackground(userID, date string, opt edition.WriteOptions) bool {
	return s.jobs.start(userID, time.Hour, func(ctx context.Context) {
		if err := s.Editions.Write(ctx, userID, date, opt); err != nil {
			s.Log.Error("write edition", "user", userID, "date", date, "err", err)
		}
	})
}

// regenerate rewrites the AI sections of an edition (all of them, or one)
// with the reader's own model or the cloud one, in the background.
func (s *Server) regenerate(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	ctx := r.Context()
	u := userFrom(ctx)
	date := r.PathValue("date")
	if _, err := s.Store.EditionByDate(ctx, u.ID, date); err != nil {
		http.NotFound(w, r)
		return
	}
	provider := r.PostForm.Get("provider")
	if provider != edition.Local && provider != edition.Cloud {
		http.Error(w, "choose local or cloud", http.StatusBadRequest)
		return
	}
	opt := edition.WriteOptions{Provider: provider, Wait: 30 * time.Second, QueueWait: queueWait}
	if k := r.PostForm.Get("section"); k != "" {
		opt.Kinds = []string{k}
	}
	notice := "writing"
	if s.Editions == nil || !s.writeInBackground(u.ID, date, opt) {
		notice = "busy"
	}
	target := s.Base + "/editions/" + date
	if date == time.Now().In(s.readerLoc(ctx, u.ID)).Format("2006-01-02") {
		target = s.Base + "/"
	}
	http.Redirect(w, r, target+"?saved="+notice, http.StatusSeeOther)
}

func (s *Server) backIssues(w http.ResponseWriter, r *http.Request) {
	dates, err := s.Store.EditionDates(r.Context(), userFrom(r.Context()).ID, 120)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, "editions", http.StatusOK, view{Title: "Back issues", Data: dates})
}

// buildNow makes today's paper: it gathers the reader's sources afresh,
// reads the new stories, puts the paper together and has the AI write it,
// all in the background. The page refreshes itself until it's done.
func (s *Server) buildNow(w http.ResponseWriter, r *http.Request) {
	if s.Editions == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	u := userFrom(r.Context())
	started := s.jobs.start(u.ID, time.Hour, func(ctx context.Context) {
		if s.Collect != nil {
			srcs, err := s.Store.Sources(ctx, u.ID)
			if err != nil {
				s.Log.Error("make paper: sources", "user", u.ID, "err", err)
			}
			var on []store.Source
			for _, src := range srcs {
				if src.Enabled {
					on = append(on, src)
				}
			}
			s.Collect.RunAll(ctx, on, 4)
		}
		if _, err := s.Editions.Build(ctx, u.ID, edition.WriteOptions{Provider: edition.Auto, Wait: 30 * time.Second, QueueWait: queueWait}); err != nil {
			s.Log.Error("make paper", "user", u.ID, "err", err)
		}
	})
	notice := "gathering"
	if !started {
		notice = "busy"
	}
	http.Redirect(w, r, s.Base+"/?saved="+notice, http.StatusSeeOther)
}

// rate records a thumbs up or down and returns to the article.
func (s *Server) rate(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := userFrom(r.Context())
	id := pathID(r)
	date, err := s.Store.RecordFeedback(r.Context(), u.ID, id, r.PostForm.Get("kind"))
	if msg, ok := userError(err); ok {
		http.Error(w, msg, http.StatusBadRequest)
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	target := s.Base + "/editions/" + date
	if date == time.Now().In(s.readerLoc(r.Context(), u.ID)).Format("2006-01-02") {
		target = s.Base + "/"
	}
	http.Redirect(w, r, fmt.Sprintf("%s#a%d", target, id), http.StatusSeeOther)
}

// hideSender keeps an email's sender out of the reader's papers from now
// on, and takes their mail out of this paper.
func (s *Server) hideSender(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	date, _, err := s.Store.HideSenderOf(r.Context(), u.ID, pathID(r))
	if msg, ok := userError(err); ok {
		http.Error(w, msg, http.StatusBadRequest)
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	target := s.Base + "/editions/" + date
	if date == time.Now().In(s.readerLoc(r.Context(), u.ID)).Format("2006-01-02") {
		target = s.Base + "/"
	}
	http.Redirect(w, r, target+"?hidden=1#inbox", http.StatusSeeOther)
}

// dayLabel names a calendar day for the reader on the day they read it:
// "Today, Thursday, December 10", "Tomorrow, Friday, December 11", or just
// the date. (A paper read a day late still gets it right.)
func dayLabel(date, today string) string {
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		return date
	}
	label := d.Format("Monday, January 2")
	t, err := time.Parse("2006-01-02", today)
	if err != nil {
		return label
	}
	switch d.Sub(t) {
	case 0:
		return "Today, " + label
	case 24 * time.Hour:
		return "Tomorrow, " + label
	case -24 * time.Hour:
		return "Yesterday, " + label
	}
	return label
}

// when formats an article's time for the reader: "7:42 AM" on the edition's
// own day, otherwise "Dec 7, 7:42 PM".
func when(t time.Time, loc *time.Location, editionDate string) string {
	if t.IsZero() {
		return ""
	}
	lt := t.In(loc)
	if lt.Format("2006-01-02") == editionDate {
		return lt.Format("3:04 PM")
	}
	return lt.Format("Jan 2, 3:04 PM")
}
