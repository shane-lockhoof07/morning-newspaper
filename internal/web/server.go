// Package web serves the paper and its settings as server-rendered HTML.
//
// No page needs JavaScript: forms post and redirect. That keeps the reader
// usable on e-ink devices and old browsers, and lets the CSP forbid scripts.
// Only a crossword's page has a script, for typing in the grid; it works
// without it.
package web

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-newspaper/internal/auth"
	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/gate"
	"ai-newspaper/internal/google"
	"ai-newspaper/internal/notify"
	"ai-newspaper/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// assetURL returns a static file's path with a stamp of its contents, so a
// browser that keeps an old copy (the Nook's does) fetches each new release's.
func assetURL(base, name string) string {
	if stamp := staticStamps()[name]; stamp != "" {
		return base + "/static/" + name + "?v=" + stamp
	}
	return base + "/static/" + name
}

// staticStamps are the stamps of the static files' contents, by name.
var staticStamps = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	files, _ := fs.ReadDir(staticFS, "static")
	for _, f := range files {
		if b, err := staticFS.ReadFile("static/" + f.Name()); err == nil {
			sum := sha256.Sum256(b)
			out[f.Name()] = hex.EncodeToString(sum[:6])
		}
	}
	return out
})

// staticCaching is how long a browser may keep a static file: for good when
// the address has the stamp of what is in it now, and a day without a stamp
// (the icons). Another release's stamp gets this release's file, just now.
func staticCaching(name, stamp string) string {
	switch now := staticStamps()[name]; {
	case now == "" || (stamp != "" && stamp != now):
		return "no-store"
	case stamp == "":
		return "public, max-age=86400"
	}
	return "public, max-age=31536000, immutable"
}

type Server struct {
	Store    *store.Store
	Sessions *auth.Sessions
	Log      *slog.Logger
	Base     string // URL path prefix, e.g. "/paper"; "" serves at the root
	Demo     bool
	Hops     int // trusted proxies in front, for the client IP
	Collect  *collect.Runner
	Editions *edition.Builder
	// FindPlaces searches town names for the weather source; nil hides the search.
	FindPlaces func(ctx context.Context, name string) ([]collect.Place, error)
	// FindFeed turns a site address into its feed address; nil takes the
	// address as given.
	FindFeed func(ctx context.Context, url string) (string, error)
	// Notifier sends "your paper is ready" to phones; nil hides the option.
	Notifier *notify.Sender
	// ImageClient fetches article pictures for /img/{id}; nil serves none.
	ImageClient *http.Client
	// GoogleClient and GoogleEndpoints reach Google (zero endpoints: the real ones).
	GoogleClient    *http.Client
	GoogleEndpoints google.Endpoints
	// Puzzles makes the puzzles on demand; nil hides the button.
	Puzzles PuzzleMaker
	// Version is this build's version, for Settings › Updates.
	Version string
	// Updater looks for new releases and installs them; nil shows how to
	// update by hand instead. UpdateCommand is this install's way to do that.
	Updater       Updater
	UpdateCommand string

	jobs        jobs
	pages       map[string]*template.Template
	loginByIP   *auth.Window
	loginByUser *auth.Window
	grayFetches *gate.Gate // pictures being fetched to be made grey
	decoding    *gate.Gate // pictures being decoded
}

// WaitForJobs blocks until background AI jobs finish.
func (s *Server) WaitForJobs() { s.jobs.Wait() }

type ctxKey struct{}

func userFrom(ctx context.Context) *store.User {
	u, _ := ctx.Value(ctxKey{}).(*store.User)
	return u
}

// Handler builds the routes. Call it once.
func (s *Server) Handler() (http.Handler, error) {
	funcs := template.FuncMap{
		"asset":        assetURL,
		"weightLabel":  weightLabel,
		"weights":      func() []weightOption { return weightOptions },
		"reaches":      func() []store.ReachOption { return store.Reaches },
		"when":         when,
		"num":          num,
		"sectionTitle": sectionTitle,
		"regions":      regions,
		"dayLabel":     dayLabel,
		"pictureKinds": func() []struct{ Kind, Label string } {
			return []struct{ Kind, Label string }{{"masthead", "Header"}, {"cover", "Cover"}}
		},
	}
	s.pages = map[string]*template.Template{}
	for _, name := range []string{"setup", "login", "join", "privacy", "home", "settings", "edition", "editions", "puzzles", "puzzle", "logic"} {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/board.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		s.pages[name] = t
	}
	eink, err := template.New("eink.html").Funcs(funcs).ParseFS(templateFS, "templates/eink.html", "templates/board.html")
	if err != nil {
		return nil, err
	}
	s.pages["eink"] = eink
	printPage, err := template.New("print.html").Funcs(funcs).ParseFS(templateFS, "templates/print.html")
	if err != nil {
		return nil, err
	}
	einkPuzzle, err := template.New("eink-puzzle.html").Funcs(funcs).ParseFS(templateFS, "templates/eink-puzzle.html", "templates/board.html")
	if err != nil {
		return nil, err
	}
	s.pages["print"] = printPage
	s.pages["eink-puzzle"] = einkPuzzle
	s.loginByIP = &auth.Window{Limit: 20, Span: 15 * time.Minute}
	s.grayFetches, s.decoding = gate.New(3, 20*time.Second), gate.New(1, 20*time.Second)
	s.loginByUser = &auth.Window{Limit: 8, Span: 15 * time.Minute}

	mux := http.NewServeMux()
	route := func(pattern string, h http.HandlerFunc) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.Handle(method+" "+s.Base+path, h)
	}
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET "+s.Base+"/static/", http.StripPrefix(s.Base+"/static/", http.FileServerFS(static)))
	if s.Base != "" {
		mux.Handle("GET "+s.Base, http.RedirectHandler(s.Base+"/", http.StatusMovedPermanently))
	}
	route("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })

	route("GET /setup", s.setupPage)
	route("POST /setup", s.setupSubmit)
	route("GET /login", s.loginPage)
	route("POST /login", s.loginSubmit)
	route("POST /logout", s.logout)
	route("GET /join/{token}", s.joinPage)
	route("GET /privacy", func(w http.ResponseWriter, r *http.Request) {
		// Data: whether prompts pass through model-hub's queue, which stores them.
		s.render(w, r, "privacy", http.StatusOK, view{Title: "Privacy", Data: s.Editions != nil && s.Editions.Hub != nil})
	})
	route("POST /join/{token}", s.joinSubmit)

	route("GET /{$}", s.signedIn(s.home))
	route("GET /editions/{$}", s.signedIn(s.backIssues))
	route("GET /editions/{date}", s.signedIn(s.editionPage))
	route("POST /editions/build", s.signedIn(s.buildNow))
	route("POST /editions/{date}/regenerate", s.signedIn(s.regenerate))
	route("GET /puzzles/{$}", s.signedIn(s.puzzleList))
	route("POST /puzzles/make", s.signedIn(s.adminOnly(s.makePuzzles)))
	route("GET /puzzles/{date}/print", s.signedIn(s.printPuzzles))
	route("GET /puzzles/{date}/{kind}", s.signedIn(s.puzzlePage))
	route("POST /puzzles/{date}/{kind}", s.signedIn(s.playPuzzle))
	route("GET /puzzles/{date}/{kind}/eink", s.signedIn(s.einkLogicPage))
	route("GET /puzzles/{date}/{kind}/{picture}", s.signedIn(s.logicPicture))
	route("POST /settings/puzzles", s.signedIn(s.adminOnly(s.savePuzzleSettings)))
	route("GET /eink/{$}", s.signedIn(s.einkPage))
	route("GET /editions/{date}/eink", s.signedIn(s.einkPage))
	route("GET /editions/{date}/epub", s.signedIn(s.epubDownload))
	// An e-reader's private link: no sign-in, only the e-reader page, its
	// e-book and pictures, and saving the reader's crossword moves.
	route("GET /r/{token}/{$}", s.readerLinked(s.einkPage))
	route("GET /r/{token}/editions/{date}/epub", s.readerLinked(s.epubDownload))
	route("GET /r/{token}/img/{id}", s.readerLinked(s.articleImageBW))
	route("GET /r/{token}/pictures/{kind}", s.readerLinked(s.servePicture))
	route("POST /r/{token}/puzzles/{date}/{kind}", s.readerLinked(s.playPuzzle))
	route("GET /r/{token}/puzzles/{date}/{kind}/eink", s.readerLinked(s.einkLogicPage))
	route("GET /r/{token}/puzzles/{date}/{kind}/{picture}", s.readerLinked(s.logicPicture))
	route("POST /articles/{id}/rate", s.signedIn(s.rate))
	route("POST /articles/{id}/hide-sender", s.signedIn(s.hideSender))
	route("POST /settings/google/mail", s.signedIn(s.saveMailNote))
	route("POST /settings/google/show", s.signedIn(s.showSender))
	route("GET /img/{id}", s.signedIn(s.articleImage))
	route("GET /img/{id}/bw", s.signedIn(s.articleImageBW))
	route("GET /pictures/{kind}", s.signedIn(s.servePicture))
	route("POST /settings/pictures/{kind}", s.signedIn(s.uploadPicture))
	route("POST /settings/pictures/{kind}/delete", s.signedIn(s.deletePicture))
	route("GET /settings/{$}", s.signedIn(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.Base+"/settings/interests", http.StatusSeeOther)
	}))
	route("GET /settings/{tab}", s.signedIn(s.settingsPage))
	route("POST /settings/interests/guidance", s.signedIn(s.saveGuidance))
	route("POST /settings/interests/{id}", s.signedIn(s.saveInterest))
	route("POST /settings/sources/add", s.signedIn(s.addSource))
	route("POST /settings/sources/{id}/toggle", s.signedIn(s.toggleSource))
	route("POST /settings/sources/{id}/check", s.signedIn(s.checkSource))
	route("POST /settings/sources/{id}/delete", s.signedIn(s.deleteSource))
	route("POST /settings/preferences", s.signedIn(s.savePrefs))
	route("POST /settings/learn", s.signedIn(s.learnNow))
	route("POST /settings/notify", s.signedIn(s.saveNotify))
	route("POST /settings/notify/test", s.signedIn(s.testNotify))
	route("POST /settings/topics/add", s.signedIn(s.addTopic))
	route("POST /settings/topics/{id}/weight", s.signedIn(s.setTopicWeight))
	route("POST /settings/topics/{id}/delete", s.signedIn(s.deleteTopic))
	route("POST /settings/ai", s.signedIn(s.adminOnly(s.saveAI)))
	route("POST /settings/schedule", s.signedIn(s.adminOnly(s.saveSchedule)))
	route("POST /settings/updates", s.signedIn(s.adminOnly(s.startUpdate)))
	route("POST /settings/users/add", s.signedIn(s.adminOnly(s.addUser)))
	route("POST /settings/users/invite", s.signedIn(s.adminOnly(s.invite)))
	route("POST /settings/users/invites/{id}/delete", s.signedIn(s.adminOnly(s.deleteInvite)))
	route("POST /settings/account/password", s.signedIn(s.changePassword))
	route("POST /settings/reader-link", s.signedIn(s.newReaderLink))
	route("POST /settings/reader-link/delete", s.signedIn(s.deleteReaderLink))
	route("POST /settings/google/app", s.signedIn(s.adminOnly(s.saveGoogleApp)))
	route("POST /google/connect", s.signedIn(s.googleConnect))
	route("GET /google/callback", s.signedIn(s.googleCallback))
	route("POST /google/disconnect", s.signedIn(s.googleDisconnect))

	// Cross-origin POSTs are refused (Origin / Sec-Fetch-Site checks); with
	// SameSite=Lax cookies this is the CSRF defence. Old browsers that send
	// neither header are let through, and Lax still covers them.
	var h http.Handler = http.NewCrossOriginProtection().Handler(mux)
	return s.headers(compress(h)), nil
}

func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// form-action also names Google's sign-in: Chrome applies form-action to
		// the redirect after a form post, and "Connect Google" posts here and is
		// redirected there.
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if name, ok := strings.CutPrefix(r.URL.Path, s.Base+"/static/"); ok {
			h.Set("Cache-Control", staticCaching(name, r.URL.Query().Get("v")))
			h.Set("Vary", "Accept-Encoding") // see compress
		}
		if r.Method == http.MethodPost {
			limit := int64(64 << 10)
			if strings.HasPrefix(r.URL.Path, s.Base+"/settings/pictures/") {
				limit = maxUpload + 1<<20 // a picture, and the form around it
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

// signedIn sends a fresh server to setup and anyone without a session to
// the login page.
func (s *Server) signedIn(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if n, err := s.Store.CountUsers(ctx); err != nil {
			s.fail(w, r, err)
			return
		} else if n == 0 {
			http.Redirect(w, r, s.Base+"/setup", http.StatusSeeOther)
			return
		}
		var user *store.User
		if c, err := r.Cookie(auth.CookieName); err == nil {
			if id, ok, err := s.Sessions.Lookup(ctx, c.Value); err != nil {
				s.fail(w, r, err)
				return
			} else if ok {
				user, _ = s.Store.UserByID(ctx, id)
			}
		}
		if user == nil {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, s.Base+"/login", http.StatusSeeOther)
			} else {
				http.Error(w, "signed out", http.StatusUnauthorized)
			}
			return
		}
		next(w, r.WithContext(context.WithValue(ctx, ctxKey{}, user)))
	}
}

// readerLinked lets in the holder of a user's e-reader link (see
// store.NewReaderLink) as that user, for the e-reader pages only.
func (s *Server) readerLinked(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		token := r.PathValue("token")
		user, err := s.Store.UserByReaderToken(ctx, token)
		if errors.Is(err, store.ErrNotFound) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte("This reading link doesn't open a paper. It may have been turned off or replaced: make a new one under Settings, Account.\n"))
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		ctx = context.WithValue(ctx, ctxKey{}, user)
		next(w, r.WithContext(context.WithValue(ctx, readerTokenKey{}, token)))
	}
}

// readerTokenKey marks a request let in by an e-reader link; its value is
// the link's secret, for the page's own links.
type readerTokenKey struct{}

func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if u := userFrom(r.Context()); u == nil || !u.IsAdmin {
			http.Error(w, "admins only", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// csp is the Content-Security-Policy of every page.
const csp = "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self' https://accounts.google.com; frame-ancestors 'none'; base-uri 'none'"

// view is what every template gets.
type view struct {
	Base   string
	Title  string
	User   *store.User
	Demo   bool
	Error  string
	Notice string
	Today  string
	// Puzzles shows their link in the navigation.
	Puzzles bool
	// Dateline replaces today's date in the masthead (an edition's own date).
	Dateline string
	Refresh  int // seconds; reloads the page while something is being written
	Data     any
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, status int, v view) {
	v.Base, v.Demo, v.User = s.Base, s.Demo, userFrom(r.Context())
	if v.User != nil {
		set, err := s.Store.PuzzleSettings(r.Context())
		v.Puzzles = err == nil && set.Enabled
	}
	v.Today = time.Now().Format("Monday, January 2, 2006")
	if v.Dateline != "" {
		v.Today = v.Dateline
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].Execute(w, v); err != nil {
		s.Log.Error("render", "page", page, "err", err)
	}
}

// fail logs an unexpected error and shows a generic page, never the error.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("request failed", "path", r.URL.Path, "err", err)
	http.Error(w, "Something went wrong. It has been logged.", http.StatusInternalServerError)
}

// userError reports whether err is one to explain to the user (theirs to fix,
// or the server is busy), and its message.
func userError(err error) (string, bool) {
	if errors.Is(err, store.ErrInvalid) {
		return strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "), true
	}
	if errors.Is(err, store.ErrNotFound) {
		return "That item no longer exists.", true
	}
	if errors.Is(err, auth.ErrBusy) {
		return "The server is busy with other sign-ins. Wait a few seconds and try again.", true
	}
	return "", false
}

// errorStatus is the HTTP status for an error userError explains.
func errorStatus(w http.ResponseWriter, err error) int {
	if errors.Is(err, auth.ErrBusy) {
		w.Header().Set("Retry-After", "5")
		return http.StatusServiceUnavailable
	}
	return http.StatusBadRequest
}

// num formats a number from stored JSON (float64) without decimals; other
// values print as they are, and missing ones as an empty string.
func num(v any) string {
	switch n := v.(type) {
	case float64:
		return strconv.FormatFloat(math.Round(n), 'f', 0, 64)
	case int:
		return strconv.Itoa(n)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// sectionTitle is a section's heading: "news:Science" is "Science".
func sectionTitle(kind string) string {
	switch {
	case kind == "weather":
		return "Weather"
	case kind == "calendar":
		return "Your day"
	case kind == "training":
		return "Your training"
	case kind == "mail":
		return "Your inbox"
	case strings.HasPrefix(kind, "news:"):
		return strings.TrimPrefix(kind, "news:")
	}
	return kind
}

type region struct{ Code, Name string }

// regions lists the news-search editions, United States first.
func regions() []region {
	out := []region{{"US", store.SearchRegions["US"]}}
	for _, c := range []string{"GB", "CA", "AU", "IE", "NZ", "IN", "ZA"} {
		out = append(out, region{c, store.SearchRegions[c]})
	}
	return out
}
