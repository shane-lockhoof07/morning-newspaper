package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/auth"
	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/store"
)

// ------------------------------------------------------- setup and login --

func (s *Server) noUsers(w http.ResponseWriter, r *http.Request) bool {
	n, err := s.Store.CountUsers(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	if n > 0 {
		http.Redirect(w, r, s.Base+"/login", http.StatusSeeOther)
		return false
	}
	return true
}

// The first visit to a new server creates its admin account in the browser,
// so nobody needs a terminal to get started.
func (s *Server) setupPage(w http.ResponseWriter, r *http.Request) {
	if s.noUsers(w, r) {
		s.render(w, r, "setup", http.StatusOK, view{Title: "Welcome"})
	}
}

func (s *Server) setupSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.noUsers(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	keep := map[string]string{"username": f.Get("username"), "display_name": f.Get("display_name")}
	if f.Get("password") != f.Get("password2") {
		s.render(w, r, "setup", http.StatusBadRequest, view{Title: "Welcome", Error: "The passwords don't match.", Data: keep})
		return
	}
	// CreateUser makes the first user an admin inside its own transaction,
	// so two racing setup requests can't both get an empty server.
	id, err := s.Store.CreateUser(r.Context(), f.Get("username"), f.Get("display_name"), f.Get("password"), true)
	if msg, ok := userError(err); ok {
		s.render(w, r, "setup", errorStatus(w, err), view{Title: "Welcome", Error: msg, Data: keep})
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	s.startSession(w, r, id, "/settings/interests?saved=welcome")
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if n, _ := s.Store.CountUsers(r.Context()); n == 0 {
		http.Redirect(w, r, s.Base+"/setup", http.StatusSeeOther)
		return
	}
	s.render(w, r, "login", http.StatusOK, view{Title: "Sign in"})
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	username := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	ip := auth.ClientIP(r, s.Hops)
	// Counted now and taken back if it succeeds, so that attempts made all at
	// once are counted too.
	tooMany := !s.loginByIP.Take(ip)
	if !tooMany && !s.loginByUser.Take(username) {
		s.loginByIP.Undo(ip)
		tooMany = true
	}
	if tooMany {
		s.render(w, r, "login", http.StatusTooManyRequests, view{Title: "Sign in",
			Error: "Too many attempts. Wait a few minutes and try again."})
		return
	}
	id, ok, err := s.Store.Authenticate(r.Context(), username, r.PostForm.Get("password"))
	if err != nil {
		s.loginByIP.Undo(ip)
		s.loginByUser.Undo(username)
		if msg, ok := userError(err); ok {
			s.render(w, r, "login", errorStatus(w, err), view{Title: "Sign in", Error: msg})
			return
		}
		s.fail(w, r, err)
		return
	}
	if !ok {
		s.render(w, r, "login", http.StatusUnauthorized, view{Title: "Sign in", Error: "Wrong username or password."})
		return
	}
	s.loginByIP.Undo(ip)
	s.loginByUser.Reset(username)
	s.startSession(w, r, id, "/")
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID, next string) {
	token, err := s.Sessions.Create(r.Context(), userID, r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Sessions.SetCookie(w, token)
	http.Redirect(w, r, s.Base+next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.Sessions.Revoke(r.Context(), c.Value)
	}
	s.Sessions.ClearCookie(w)
	http.Redirect(w, r, s.Base+"/login", http.StatusSeeOther)
}

// ------------------------------------------------------------- settings --

type tab struct{ ID, Label string }

func (s *Server) tabs(u *store.User) []tab {
	t := []tab{{"interests", "Interests"}, {"sources", "Sources"}, {"preferences", "Preferences"}, {"google", "Google"}}
	if u.IsAdmin {
		t = append(t, tab{"ai", "AI"}, tab{"users", "Users"}, tab{"updates", "Updates"})
	}
	return append(t, tab{"account", "Account"})
}

type settingsData struct {
	Tab     string
	Tabs    []tab
	Sources []store.Source
	Prefs   *store.Prefs
	AI      *store.AISettings
	Users   []store.User
	Invites []store.Invite
	// InviteURL is an invitation's link, shown only when it was just made.
	InviteURL string

	Schedule    store.Schedule
	Puzzles     store.PuzzleSettings
	Notify      *store.Notify
	CanNotify   bool
	LocalModels []string // installed on the AI computer
	LocalStatus string   // plain-words result of checking it
	LocalOK     bool
	Form        map[string]string // values to put back after an error

	Update  *updateView
	Version string

	Interests []interestRow
	Sections  []sectionRow
	AddForm   map[string]string // Form, when it was the new-interest form

	Learned  store.Learned
	Likes    []edition.Leaning
	Dislikes []edition.Leaning
	Learning bool // a rewrite of the note is running

	GoogleApp       *store.GoogleApp
	Google          *store.GoogleAccount
	MailNote        string
	HiddenSenders   []store.HiddenSender
	GoogleRedirect  string
	RedirectProblem string
	GoogleSources   []store.Source

	PlaceQuery  string
	Places      []collect.Place
	PlaceError  string
	PlaceSearch bool // the search is available

	Pictures map[string]string // the reader's pictures' addresses, by kind

	ReaderLink  *store.ReaderLink
	ReaderToken string // a link's secret, shown only when it was just made
}

var notices = map[string]string{
	"welcome":      "Your account is ready. Add a few subjects you care about to get your first paper; weather and particular sites are under Sources.",
	"interest":     "Interest added. Its stories appear in your next paper.",
	"source":       "Source added.",
	"site":         "That site has no news feed, so the paper will follow it through a news search instead. Its stories appear as they are published.",
	"saved":        "Saved.",
	"removed":      "Removed.",
	"password":     "Password changed. Other sessions were signed out.",
	"user":         "User added.",
	"uninvited":    "Invitation withdrawn. Its link no longer works.",
	"checked":      "Checked. See the result next to the source.",
	"notified":     "Test notification sent. It should be on your phone in a few seconds.",
	"built":        "Today's paper has been made from what your sources have so far.",
	"gathering":    "Making today's paper: gathering the news first. The page updates by itself.",
	"writing":      "Rewriting with AI. The page updates by itself when it's done.",
	"busy":         "Your paper is already being written. The page updates by itself when it's done.",
	"learning":     "Rewriting what it has learned from your ratings. Refresh in a minute.",
	"google":       "Google is connected. Your calendar and mail appear in tomorrow's paper, or now if you make today's paper again.",
	"mail":         "Saved. Your next paper's inbox follows it.",
	"shown":        "Their mail can appear in your paper again.",
	"disconnected": "Google is disconnected, and the calendar and mail it had collected are deleted.",
	"reader-off":   "The e-reader link is turned off. It no longer opens your paper.",
	"picture":      "Picture saved. It's on the e-reader page and in the e-book now.",
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	s.renderSettings(w, r, r.PathValue("tab"), http.StatusOK, "", nil)
}

func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, tabID string, status int, errMsg string, form map[string]string) {
	ctx := r.Context()
	u := userFrom(ctx)
	d := settingsData{Version: s.Version, Tab: tabID, Tabs: s.tabs(u), Form: form}
	known := false
	for _, t := range d.Tabs {
		known = known || t.ID == tabID
	}
	if !known {
		http.NotFound(w, r)
		return
	}
	var err error
	refresh := 0
	switch tabID {
	case "interests":
		err = s.loadInterests(ctx, u, &d)
	case "sources":
		var all []store.Source
		all, err = s.Store.Sources(ctx, u.ID)
		for _, src := range all {
			if !src.IsInterest() {
				d.Sources = append(d.Sources, src)
			}
		}
		d.PlaceSearch = s.FindPlaces != nil
		if q := strings.TrimSpace(r.URL.Query().Get("place")); q != "" && d.PlaceSearch {
			if len(q) > 100 {
				q = q[:100]
			}
			d.PlaceQuery = q
			pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			d.Places, err = s.FindPlaces(pctx, q)
			cancel()
			if err != nil {
				s.Log.Warn("place search", "err", err)
				d.PlaceError, err = collect.Explain(err), nil
			} else if len(d.Places) == 0 {
				d.PlaceError = "No places found with that name. Try a nearby larger town."
			}
		}
	case "preferences":
		d.Prefs, err = s.Store.Prefs(ctx, u.ID)
		if err == nil {
			var times map[string]time.Time
			times, err = s.Store.PictureTimes(ctx, u.ID)
			d.Pictures = pictureURLs(s.Base, times)
		}
		if err == nil {
			d.Notify, err = s.Store.Notify(ctx, u.ID)
			d.CanNotify = s.Notifier != nil
		}
		if err == nil {
			d.AI, err = s.Store.AISettings(ctx)
		}
	case "ai":
		if d.AI, err = s.Store.AISettings(ctx); err == nil {
			d.Schedule, err = s.Store.Schedule(ctx)
		}
		if err == nil {
			d.Puzzles, err = s.Store.PuzzleSettings(ctx)
		}
		if err == nil && d.AI.LocalURL != "" {
			o := ai.NewOllama(d.AI.LocalURL, d.AI.LocalModel)
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			d.LocalModels, _ = o.Models(pctx)
			if d.AI.LocalModel != "" {
				perr := o.Ping(pctx)
				d.LocalOK = perr == nil
				switch {
				case perr == nil:
					d.LocalStatus = "Connected. " + d.AI.LocalModel + " is installed and ready."
				case errors.Is(perr, ai.ErrUnavailable):
					d.LocalStatus = "Your AI computer isn't answering right now. That's normal if it's asleep; it's woken up overnight."
				default:
					d.LocalStatus = perr.Error()
				}
			}
			cancel()
		}
	case "updates":
		d.Update = s.updateView(ctx)
		refresh = d.Update.Refresh
	case "users":
		if d.Users, err = s.Store.ListUsers(ctx); err == nil {
			d.Invites, err = s.Store.PendingInvites(ctx)
		}
		d.InviteURL = form["invite_url"]
	case "account":
		d.ReaderLink, err = s.Store.ReaderLinkFor(ctx, u.ID)
		if l := d.ReaderLink; l != nil {
			loc := s.readerLoc(ctx, u.ID)
			l.CreatedAt, l.LastUsed = l.CreatedAt.In(loc), l.LastUsed.In(loc)
		}
		d.ReaderToken = form["reader_token"]
	case "google":
		if d.GoogleApp, err = s.Store.GoogleApp(ctx); err == nil {
			d.Google, err = s.Store.GoogleAccount(ctx, u.ID)
		}
		if err == nil {
			var all []store.Source
			all, err = s.Store.Sources(ctx, u.ID)
			for _, src := range all {
				if src.Kind == "google_calendar" || src.Kind == "gmail" {
					d.GoogleSources = append(d.GoogleSources, src)
				}
			}
		}
		if err == nil {
			d.MailNote, err = s.Store.MailNote(ctx, u.ID)
		}
		if err == nil {
			d.HiddenSenders, err = s.Store.HiddenSenders(ctx, u.ID)
		}
		d.GoogleRedirect, d.RedirectProblem = s.googleRedirect(r), s.redirectProblem(r)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, "settings", status, view{Title: "Settings", Error: errMsg, Refresh: refresh,
		Notice: notices[r.URL.Query().Get("saved")], Data: d})
}

// afterPost redirects on success, re-renders the tab with the message on a
// user error, and fails otherwise.
func (s *Server) afterPost(w http.ResponseWriter, r *http.Request, tabID, notice string, err error) {
	if err == nil {
		http.Redirect(w, r, s.Base+"/settings/"+tabID+"?saved="+notice, http.StatusSeeOther)
		return
	}
	if msg, ok := userError(err); ok {
		s.renderSettings(w, r, tabID, errorStatus(w, err), msg, formValues(r))
		return
	}
	s.fail(w, r, err)
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func (s *Server) addSource(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	in := store.SourceInput{Kind: f.Get("kind"), Name: f.Get("name"), Config: map[string]string{}, Secrets: map[string]string{}}
	for _, k := range []string{"url", "topic", "latitude", "longitude", "units", "query", "description", "region", "reach"} {
		in.Config[k] = f.Get(k)
	}
	if t := f.Get("token"); t != "" {
		in.Secrets["token"] = t
	}
	u := userFrom(r.Context())
	ctx := r.Context()
	tab, notice := "sources", "source"
	if in.Kind == "search" {
		tab, notice = "interests", "interest"
	}
	// A site's home page is fine: find its feed, so nobody needs to know
	// what RSS is.
	if in.Kind == "rss" && s.FindFeed != nil && isWebAddress(in.Config["url"]) {
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		feed, err := s.FindFeed(fctx, strings.TrimSpace(in.Config["url"]))
		cancel()
		switch {
		case errors.Is(err, collect.ErrNoFeedFound):
			// No feed: follow the site through the news search instead.
			u, _ := url.Parse(strings.TrimSpace(in.Config["url"]))
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			in.Kind = "search"
			in.Config["site"], in.Config["query"] = host, "site:"+host
			if strings.TrimSpace(in.Name) == "" {
				in.Name = host
			}
			notice = "site"
		case err != nil:
			s.Log.Info("find feed", "url", in.Config["url"], "err", err)
			s.renderSettings(w, r, "sources", http.StatusBadRequest, collect.Explain(err), formValues(r))
			return
		default:
			in.Config["url"] = feed
		}
	}
	id, err := s.Store.AddSource(ctx, u.ID, in)
	if err == nil && in.Kind == "search" && in.Config["site"] == "" {
		weight := formWeight(r)
		if weight < 0 {
			weight = 1
		}
		err = s.Store.EnsureTopic(ctx, u.ID, strings.TrimSpace(in.Name), weight)
	}
	if err == nil {
		s.check(ctx, u.ID, id) // so the list shows at once whether it works
	}
	s.afterPost(w, r, tab, notice, err)
}

func isWebAddress(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// formValues are the posted fields to put back into a form after an error,
// without anything secret.
func formValues(r *http.Request) map[string]string {
	form := map[string]string{}
	for k := range r.PostForm {
		if !strings.Contains(k, "password") && !strings.Contains(k, "token") && !strings.Contains(k, "key") {
			form[k] = r.PostForm.Get(k)
		}
	}
	return form
}

func (s *Server) check(ctx context.Context, userID string, id int64) error {
	src, err := s.Store.SourceByID(ctx, userID, id)
	if err != nil || s.Collect == nil {
		return err
	}
	s.Collect.RunOne(ctx, *src)
	return nil
}

func (s *Server) checkSource(w http.ResponseWriter, r *http.Request) {
	err := s.check(r.Context(), userFrom(r.Context()).ID, pathID(r))
	s.afterPost(w, r, s.sourceTab(r), "checked", err)
}

func (s *Server) toggleSource(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	err := s.Store.SetSourceEnabled(r.Context(), userFrom(r.Context()).ID, pathID(r), r.PostForm.Get("enabled") == "1")
	s.afterPost(w, r, s.sourceTab(r), "saved", err)
}

func (s *Server) deleteSource(w http.ResponseWriter, r *http.Request) {
	tab, remove := s.sourceTab(r), s.Store.DeleteSource
	if tab == "interests" {
		remove = s.Store.DeleteInterest
	}
	err := remove(r.Context(), userFrom(r.Context()).ID, pathID(r))
	s.afterPost(w, r, tab, "removed", err)
}

func (s *Server) savePrefs(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	id := userFrom(r.Context()).ID
	p, err := s.Store.Prefs(r.Context(), id)
	if err == nil {
		p.CloudMode, p.Timezone = f.Get("cloud_mode"), strings.TrimSpace(f.Get("timezone"))
		p.Calm, p.Style = f.Get("calm") == "on", f.Get("style")
		err = s.Store.SavePrefs(r.Context(), id, *p)
	}
	s.afterPost(w, r, "preferences", "saved", err)
}

type weightOption struct {
	Value float64
	Label string
}

var weightOptions = []weightOption{{0, "Never"}, {0.5, "Less"}, {1, "Normal"}, {2, "More"}, {3, "Lots"}}

func weightLabel(w float64) string {
	best := weightOptions[0]
	for _, o := range weightOptions {
		if d, bd := o.Value-w, best.Value-w; d*d < bd*bd {
			best = o
		}
	}
	return best.Label
}

func formWeight(r *http.Request) float64 {
	w, err := strconv.ParseFloat(r.PostForm.Get("weight"), 64)
	if err != nil {
		return -1 // rejected by the store
	}
	return w
}

func (s *Server) addTopic(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	err := s.Store.AddTopic(r.Context(), userFrom(r.Context()).ID, r.PostForm.Get("name"), formWeight(r))
	s.afterPost(w, r, "interests", "saved", err)
}

func (s *Server) setTopicWeight(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	err := s.Store.SetTopicWeight(r.Context(), userFrom(r.Context()).ID, pathID(r), formWeight(r))
	s.afterPost(w, r, "interests", "saved", err)
}

func (s *Server) deleteTopic(w http.ResponseWriter, r *http.Request) {
	err := s.Store.DeleteTopic(r.Context(), userFrom(r.Context()).ID, pathID(r))
	s.afterPost(w, r, "interests", "removed", err)
}

func (s *Server) saveAI(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	err := s.Store.SaveAISettings(r.Context(), store.AISettings{
		LocalURL: f.Get("local_url"), LocalModel: f.Get("local_model"), EmbedModel: f.Get("embed_model"),
		CloudProvider: f.Get("cloud_provider"), CloudModel: f.Get("cloud_model"),
	}, f.Get("cloud_key"), f.Get("clear_cloud_key") == "1")
	s.afterPost(w, r, "ai", "saved", err)
}

// paperURL is the address this request reached the paper at, so a phone
// notification opens it the same way (LAN name or Tailscale name).
func (s *Server) paperURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || (s.Hops > 0 && r.Header.Get("X-Forwarded-Proto") == "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host + s.Base + "/"
}

func (s *Server) saveNotify(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	err := s.Store.SaveNotify(r.Context(), userFrom(r.Context()).ID, store.Notify{URL: strings.TrimSpace(f.Get("notify_url")),
		DeliverAt: strings.TrimSpace(f.Get("deliver_at")), PaperURL: s.paperURL(r)})
	s.afterPost(w, r, "preferences", "saved", err)
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	n, err := s.Store.Notify(ctx, userFrom(ctx).ID)
	if err == nil && (n == nil || s.Notifier == nil) {
		s.renderSettings(w, r, "preferences", http.StatusBadRequest, "Save a notification address first.", nil)
		return
	}
	if err == nil {
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = s.Notifier.Send(tctx, n, time.UTC, true)
		cancel()
		if err != nil {
			s.Log.Info("test notification", "err", err)
			s.renderSettings(w, r, "preferences", http.StatusBadRequest, "The notification couldn't be sent: "+collect.Explain(err), nil)
			return
		}
	}
	s.afterPost(w, r, "preferences", "notified", err)
}

func (s *Server) saveSchedule(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	wait, err := strconv.Atoi(f.Get("wait_minutes"))
	if err != nil {
		wait = -1
	}
	err = s.Store.SaveSchedule(r.Context(), store.Schedule{Enabled: f.Get("enabled") == "1", Time: strings.TrimSpace(f.Get("time")),
		Timezone: strings.TrimSpace(f.Get("timezone")), WaitMinutes: wait})
	s.afterPost(w, r, "ai", "saved", err)
}

func (s *Server) addUser(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	_, err := s.Store.CreateUser(r.Context(), f.Get("username"), f.Get("display_name"), f.Get("password"), f.Get("admin") == "1")
	s.afterPost(w, r, "users", "user", err)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	u := userFrom(r.Context())
	if f.Get("new_password") != f.Get("new_password2") {
		s.renderSettings(w, r, "account", http.StatusBadRequest, "The new passwords don't match.", nil)
		return
	}
	err := s.Store.ChangePassword(r.Context(), u.ID, f.Get("current_password"), f.Get("new_password"))
	if err == nil {
		c, _ := r.Cookie(auth.CookieName)
		keep := ""
		if c != nil {
			keep = c.Value
		}
		err = s.Sessions.RevokeAll(r.Context(), u.ID, keep)
	}
	s.afterPost(w, r, "account", "password", err)
}

// newReaderLink makes the reader a new e-reader link, replacing the old,
// and shows its secret this once.
func (s *Server) newReaderLink(w http.ResponseWriter, r *http.Request) {
	token, err := s.Store.NewReaderLink(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderSettings(w, r, "account", http.StatusOK, "", map[string]string{"reader_token": token})
}

func (s *Server) deleteReaderLink(w http.ResponseWriter, r *http.Request) {
	s.afterPost(w, r, "account", "reader-off", s.Store.DeleteReaderLink(r.Context(), userFrom(r.Context()).ID))
}

// learnNow rewrites the reader's learned note in the background.
func (s *Server) learnNow(w http.ResponseWriter, r *http.Request) {
	if s.Editions == nil {
		http.Error(w, "not available", http.StatusServiceUnavailable)
		return
	}
	u := userFrom(r.Context())
	notice := "learning"
	if !s.jobs.start(u.ID, 15*time.Minute, func(ctx context.Context) {
		if err := s.Editions.Learn(ctx, u.ID, edition.WriteOptions{Provider: edition.Auto, QueueWait: queueWait}); err != nil {
			s.Log.Warn("learned note", "user", u.ID, "err", err)
		}
	}) {
		notice = "busy"
	}
	http.Redirect(w, r, s.Base+"/settings/interests?saved="+notice, http.StatusSeeOther)
}

// saveMailNote stores what the reader says about their mail.
func (s *Server) saveMailNote(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	err := s.Store.SaveMailNote(r.Context(), userFrom(r.Context()).ID, r.PostForm.Get("mail_note"))
	s.afterPost(w, r, "google", "mail", err)
}

// showSender lets a hidden sender's mail back into the paper.
func (s *Server) showSender(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	err := s.Store.ShowSender(r.Context(), userFrom(r.Context()).ID, r.PostForm.Get("address"))
	s.afterPost(w, r, "google", "shown", err)
}
